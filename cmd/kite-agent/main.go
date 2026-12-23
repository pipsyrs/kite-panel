// Command kite-agent runs on each managed server and executes catalog recipes for the controller.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"github.com/kitepanel/kitepanel"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"

	"github.com/kitepanel/kitepanel/internal/agent"
	"github.com/kitepanel/kitepanel/internal/offsite"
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

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "KitePanel agent %s\n\nUsage:\n  kite-agent enroll --url URL --token TOKEN [--fingerprint sha256:..]\n  kite-agent run [--dry-run]\n  kite-agent decrypt-backup IN.kpenc OUT\n  kite-agent version\n", Version)
		os.Exit(2)
	}
	defConfig := envOr("KITE_AGENT_CONFIG", "/etc/kite-agent/agent.json")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "enroll":
		fs := flag.NewFlagSet("enroll", flag.ExitOnError)
		url := fs.String("url", "", "controller URL, e.g. https://panel.example.com:7800")
		token := fs.String("token", "", "one-time enrollment token")
		fp := fs.String("fingerprint", "", "controller certificate fingerprint (sha256:...) for self-signed certs")
		cfgPath := fs.String("config", defConfig, "config file")
		fs.Parse(os.Args[2:])
		if *url == "" || *token == "" {
			fatal("--url and --token are required")
		}
		if err := agent.Enroll(ctx, *url, *token, *fp, *cfgPath); err != nil {
			fatal(err.Error())
		}
		fmt.Println("enrolled; credentials saved to", *cfgPath)
	case "run":
		debug.SetGCPercent(50) // a steady small program: less memory for a little more CPU
		fs := flag.NewFlagSet("run", flag.ExitOnError)
		cfgPath := fs.String("config", defConfig, "config file")
		dry := fs.Bool("dry-run", envBool("KITE_AGENT_DRY_RUN"), "log recipe commands instead of executing them")
		fs.Parse(os.Args[2:])
		cfg, err := agent.LoadConfig(*cfgPath)
		if err != nil {
			fatal(agent.ErrNotEnrolled.Error())
		}
		if os.Geteuid() != 0 && !*dry {
			slog.Warn("not running as root: installs will fail (use --dry-run for testing)")
		} else if !*dry {
			installServerCLI()
		}
		agent.New(cfg, Version, *dry).Run(ctx)
	case "archive-zip": // internal: run as a website's user by the agent
		if len(os.Args) != 3 {
			fatal("usage: kite-agent archive-zip DIR > file.zip")
		}
		w := bufio.NewWriterSize(os.Stdout, 1<<20)
		err := agent.ZipDir(os.Args[2], w, func(m string) { fmt.Fprintln(os.Stderr, "skipped "+m) })
		if err == nil {
			err = w.Flush()
		}
		if err != nil {
			fatal(err.Error())
		}
	case "archive-unzip": // internal: run as a website's user by the agent
		if len(os.Args) != 3 {
			fatal("usage: kite-agent archive-unzip DIR < file.zip")
		}
		fi, err := os.Stdin.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			fatal("the archive must be given as a file on stdin")
		}
		if err := agent.Unzip(os.Stdin, fi.Size(), os.Args[2]); err != nil {
			fatal(err.Error())
		}
	case "malware-scan": // internal: started by the agent with low priority
		agent.LowPriority()
		if err := agent.RunMalwareScan(ctx, os.Stdin, os.Stdout); err != nil {
			fatal(err.Error())
		}
	case "decrypt-backup": // off-site copies can be read without the panel, e.g. after losing the server
		if len(os.Args) != 4 {
			fatal("usage: kite-agent decrypt-backup IN.kpenc OUT (passphrase from KP_BACKUP_PASSPHRASE or stdin)")
		}
		if err := decryptBackup(os.Args[2], os.Args[3]); err != nil {
			fatal(err.Error())
		}
	case "version":
		fmt.Println(Version)
	default:
		fatal("unknown command " + os.Args[1])
	}
}

func decryptBackup(in, out string) error {
	pass := os.Getenv("KP_BACKUP_PASSPHRASE")
	if pass == "" {
		fmt.Fprint(os.Stderr, "Passphrase: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		pass = strings.TrimRight(line, "\r\n")
	}
	src, err := os.Open(in)
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := os.Stat(out); err == nil {
		return fmt.Errorf("%s already exists", out)
	}
	dst, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := offsite.Decrypt(dst, src, pass); err != nil {
		dst.Close()
		os.Remove(out)
		return err
	}
	return dst.Close()
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envBool(k string) bool {
	b, _ := strconv.ParseBool(os.Getenv(k))
	return b
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "error:", msg)
	os.Exit(1)
}
