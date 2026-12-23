// Command kitepanel is the KitePanel controller: web panel, API and agent hub.
package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kitepanel/kitepanel"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/api"
	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/config"
	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/tlsutil"
	"github.com/kitepanel/kitepanel/internal/updater"
	"github.com/kitepanel/kitepanel/web"
)

// Version is set at build time with -ldflags "-X main.Version=x.y.z";
// without it the VERSION file is used, marked as a dev build.
// -X only works on a variable without a non-constant initializer, so the default is set in init.
var Version string

func init() {
	if Version == "" {
		Version = kitepanel.Version() + "-dev"
	}
}

const usage = `KitePanel %s

Usage:
  kitepanel serve [flags]               start the panel (default)
  kitepanel reset-password <user> [flags]  set a new random password for a user
  kitepanel add-server <name> [flags]       register a server and print a one-time agent token
  kitepanel restore <file> [flags]          restore a panel backup (stop the panel first)
  kitepanel recaptcha-off [flags]           turn off reCAPTCHA on the sign-in page (keys are kept)
  kitepanel version

Recovery (work without the web panel; run as the panel user, or use the "kitepanel" server command as root):
  kitepanel info [flags]                    panel URL, port, entrance path, access settings and users
  kitepanel users [flags]                   list the panel users
  kitepanel entrance [show|new|off] [flags] show, renew or remove the secret entrance path
  kitepanel ip-allow-off [flags]            clear the IP allow-list
  kitepanel 2fa-off <user> [flags]          turn off two-factor sign-in for a user
  kitepanel enable-user <user> [flags]      re-activate a disabled user
  kitepanel rotate-key [flags]              encrypt stored secrets with a new key (stop the panel first)

Run "kitepanel serve -h" for flags. Flags can also be set with KITEPANEL_* environment variables.
`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(args)
	case "reset-password":
		err = resetPassword(args)
	case "add-server":
		err = addServer(args)
	case "restore":
		err = restorePanel(args)
	case "recaptcha-off":
		err = recaptchaOff(args)
	case "info":
		err = panelInfo(args)
	case "users":
		err = listUsers(args)
	case "entrance":
		err = entrance(args)
	case "ip-allow-off":
		err = ipAllowOff(args)
	case "2fa-off":
		err = twoFAOff(args)
	case "enable-user":
		err = enableUser(args)
	case "rotate-key":
		err = rotateKey(args)
	case "version":
		fmt.Println(Version)
	default:
		fmt.Fprintf(os.Stderr, usage, Version)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	syscall.Umask(0o077) // data files are private to the panel user
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir)
	if errors.Is(err, store.ErrMigration) {
		// The database is unchanged: go back to the version before this update.
		if rerr := updater.New("", Version).Rollback(); rerr == nil {
			return fmt.Errorf("%w (went back to the previous version of the panel)", err)
		}
	}
	if err != nil {
		return err
	}
	defer st.Close()
	sealer, err := loadSealer(st, cfg.DataDir)
	if err != nil {
		return err
	}
	// Development (Vite origin) keeps the panel reachable without a secret entrance path.
	if err := bootstrapOwner(st, cfg.DataDir, cfg.DevCORS == ""); err != nil {
		return err
	}

	var fingerprint, pin string
	certFile, keyFile := cfg.CertFile, cfg.KeyFile
	if cfg.TLS && certFile == "" {
		if certFile, keyFile, err = tlsutil.EnsureSelfSigned(cfg.DataDir); err != nil {
			return err
		}
		// Self-signed: agents and the install command pin it.
		fingerprint, _ = tlsutil.Fingerprint(certFile)
		pin, _ = tlsutil.SPKIPin(certFile)
	}

	var certs *tlsutil.Reloader
	if cfg.TLS {
		if certs, err = tlsutil.NewReloader(certFile, keyFile); err != nil {
			return err
		}
	}
	opts := api.Options{Config: cfg, Store: st, Hub: hub.New(st), Sealer: sealer, Version: Version,
		Fingerprint: fingerprint, SPKIPin: pin, Web: web.Dist()}
	if fingerprint != "" {
		opts.CertFile, opts.KeyFile, opts.ReloadTLS = certFile, keyFile, certs.Reload
	}
	srv := api.New(opts)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go srv.RunScheduler(ctx)
	defer stop()
	srv.Shutdown = stop
	srv.StartWorkers(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	if certs != nil {
		httpSrv.TLSConfig.GetCertificate = certs.GetCertificate // reloads without a restart
	}
	errc := make(chan error, 1)
	go func() {
		if cfg.TLS {
			slog.Info("KitePanel listening", "addr", "https://"+cfg.Addr, "version", Version, "fingerprint", fingerprint)
			errc <- httpSrv.ListenAndServeTLS("", "")
		} else {
			slog.Warn("TLS disabled: use only behind a TLS-terminating proxy or for development")
			slog.Info("KitePanel listening", "addr", "http://"+cfg.Addr, "version", Version)
			errc <- httpSrv.ListenAndServe()
		}
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpSrv.Shutdown(sctx)
}

// bootstrapOwner creates the first owner on a fresh install with a random username and
// password and, unless in development, a random security entrance path. The details are
// printed once and stored in initial-credentials (0600) for the installer.
func bootstrapOwner(st *store.Store, dataDir string, entrance bool) error {
	ctx := context.Background()
	n, err := st.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	user := "kp" + randomString(6, "abcdefghijkmnpqrstuvwxyz23456789")
	pw := secure.Token(12)
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if err := st.CreateUser(ctx, &store.User{Username: user, PasswordHash: hash, Role: auth.RoleOwner}); err != nil {
		return err
	}
	creds := "username: " + user + "\npassword: " + pw + "\n"
	if entrance {
		entry := randomString(10, "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789")
		if err := st.SetSettings(ctx, map[string]string{"entry_path": entry}); err != nil {
			return err
		}
		creds += "entrance: /" + entry + "\n"
	}
	path := filepath.Join(dataDir, "initial-credentials")
	if err := os.WriteFile(path, []byte(creds), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "\n  KitePanel first run - owner account created\n%s  (also saved to %s; delete it after logging in)\n\n",
		strings.ReplaceAll("  "+strings.TrimSuffix(creds, "\n"), "\n", "\n  ")+"\n", path)
	return nil
}

func randomString(n int, alphabet string) string {
	b := make([]byte, n)
	for i := range b {
		v, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err)
		}
		b[i] = alphabet[v.Int64()]
	}
	return string(b)
}

func resetPassword(args []string) error {
	if len(args) < 1 || args[0] == "" || args[0][0] == '-' {
		return errors.New("usage: kitepanel reset-password <username> [-data DIR]")
	}
	name := args[0]
	cfg, err := config.Load(args[1:])
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	u, err := st.UserByName(ctx, name)
	if err != nil {
		return fmt.Errorf("user %q not found", name)
	}
	pw := secure.Token(12)
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if err := st.SetPassword(ctx, u.ID, hash); err != nil {
		return err
	}
	_ = st.DeleteUserSessions(ctx, u.ID, "")
	_ = st.SetTOTP(ctx, u.ID, "", false) // recovery path: also clears 2FA
	st.Audit(ctx, nil, "cli", "user.password_reset", u.Username, "")
	fmt.Printf("New password for %s: %s\n(two-factor authentication was disabled for this user)\n", u.Username, pw)
	return nil
}

// recaptchaOff is the recovery path when the sign-in page's reCAPTCHA keys stop working.
func recaptchaOff(args []string) error {
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	kv, err := st.Settings(ctx)
	if err != nil {
		return err
	}
	const key = "recaptcha"
	if kv[key] == "" {
		fmt.Println("reCAPTCHA is not set up.")
		return nil
	}
	val := "" // unreadable settings are removed
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "secret.key")); err == nil {
		if sealer, err := loadSealer(st, cfg.DataDir); err == nil {
			if plain, err := sealer.Open(kv[key]); err == nil {
				var c map[string]any
				if json.Unmarshal([]byte(plain), &c) == nil {
					c["enabled"] = false
					b, _ := json.Marshal(c)
					val = sealer.Seal(string(b))
				}
			}
		}
	}
	if err := st.SetSettings(ctx, map[string]string{key: val}); err != nil {
		return err
	}
	st.Audit(ctx, nil, "cli", "settings.recaptcha", "off", "")
	fmt.Println("reCAPTCHA is off; the sign-in page stops using it within 30 seconds.")
	return nil
}

// addServer is used by the installer to enroll the panel's own host.
func addServer(args []string) error {
	if len(args) < 1 || args[0] == "" || args[0][0] == '-' {
		return errors.New("usage: kitepanel add-server <name> [-data DIR]")
	}
	cfg, err := config.Load(args[1:])
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	sv := &store.Server{Name: args[0]}
	if err := st.CreateServer(ctx, sv); err != nil {
		return err
	}
	token := secure.Token(24)
	if err := st.CreateEnrollToken(ctx, sv.ID, secure.Hash(token), time.Now().Add(time.Hour).Unix()); err != nil {
		return err
	}
	fp := ""
	if cfg.TLS && cfg.CertFile == "" {
		if cert, _, err := tlsutil.EnsureSelfSigned(cfg.DataDir); err == nil {
			fp, _ = tlsutil.Fingerprint(cert)
		}
	}
	fmt.Printf("token=%s\nfingerprint=%s\n", token, fp)
	return nil
}
