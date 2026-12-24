package api

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/store"
)

const sessionCookie = "kp_session"

type ctxKey int

const (
	ctxUser ctxKey = iota
	ctxSessionHash
	ctxSession
)

// maxMFAAttempts ends a sign-in after this many wrong 2FA codes.
const maxMFAAttempts = 5

// maxPasswordChecks bounds the memory of password hashing (64 MB each): sign-ins need no account.
const maxPasswordChecks = 4

// passwordSlot waits for a free password check; the caller must call release. Checking the
// limiters again after it keeps a burst of parallel guesses within their limits.
func (s *Server) passwordSlot(w http.ResponseWriter, r *http.Request) (release func(), ok bool) {
	t := time.NewTimer(15 * time.Second)
	defer t.Stop()
	select {
	case s.pwGate <- struct{}{}:
		return func() { <-s.pwGate }, true
	case <-r.Context().Done():
	case <-t.C:
	}
	writeErr(w, 503, "the panel is busy, try again")
	return nil, false
}

// sessionLive reports whether an open socket's session may still be used: the checks of
// requireAuth, repeated while the socket stays open.
func (s *Server) sessionLive(ctx context.Context, hash string) bool {
	sess, err := s.store.SessionByHash(ctx, hash)
	if err != nil || sess.MFAPending {
		return false
	}
	if idle := s.idleLimit(); idle > 0 && time.Since(time.Unix(sess.LastSeenAt, 0)) > idle {
		return false
	}
	u, err := s.store.UserByID(ctx, sess.UserID)
	return err == nil && !u.Disabled
}

func userFrom(ctx context.Context) *store.User {
	u, _ := ctx.Value(ctxUser).(*store.User)
	return u
}

func (s *Server) sessionHours() int {
	n, err := strconv.Atoi(s.settings.Get("session_hours"))
	if err != nil || n < 1 {
		return 12
	}
	return n
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
}

// requireAuth loads the session, rejects MFA-pending sessions and checks CSRF on writes.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A tool call of a Claude connection, checked by mcpHandler. It has no session, so
		// requireSudo refuses it.
		if mcpKeyFrom(r.Context()) != nil {
			next.ServeHTTP(w, r)
			return
		}
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeErr(w, 401, "authentication required")
			return
		}
		hash := secure.Hash(c.Value)
		sess, err := s.store.SessionByHash(r.Context(), hash)
		if err != nil || sess.MFAPending {
			writeErr(w, 401, "authentication required")
			return
		}
		u, err := s.store.UserByID(r.Context(), sess.UserID)
		if err != nil || u.Disabled {
			writeErr(w, 401, "authentication required")
			return
		}
		seen := time.Unix(sess.LastSeenAt, 0)
		if idle := s.idleLimit(); idle > 0 && time.Since(seen) > idle {
			_ = s.store.DeleteSession(r.Context(), hash)
			writeErr(w, 401, "authentication required")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !secure.Equal(r.Header.Get("X-CSRF-Token"), sess.CSRF) {
			writeErr(w, 403, "invalid CSRF token")
			return
		}
		if s.needs2FA(u) && !setupPaths[r.URL.Path] {
			writeJSON(w, 403, map[string]any{"error": "turn on two-factor authentication to continue", "setup_2fa": true})
			return
		}
		if time.Since(seen) > touchEvery {
			_ = s.store.TouchSession(r.Context(), hash)
		}
		ctx := context.WithValue(r.Context(), ctxUser, u)
		ctx = context.WithValue(ctx, ctxSessionHash, hash)
		ctx = context.WithValue(ctx, ctxSession, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requirePerm(p auth.Perm, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !auth.Can(userFrom(r.Context()).Role, p) {
			writeErr(w, 403, "permission denied")
			return
		}
		next(w, r)
	})
}

// allowedSites returns nil for "all websites" or the explicit list for restricted roles.
func (s *Server) allowedSites(ctx context.Context, u *store.User) ([]string, error) {
	if auth.AllSites(u.Role) {
		return nil, nil
	}
	return s.store.UserSiteIDs(ctx, u.ID)
}

func (s *Server) canAccessSite(ctx context.Context, u *store.User, id string) bool {
	ids, err := s.allowedSites(ctx, u)
	if err != nil {
		return false
	}
	return ids == nil || slices.Contains(ids, id)
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request, u *store.User, mfaPending bool) (string, error) {
	token := secure.Token(32)
	csrf := secure.Token(24)
	ttl := time.Duration(s.sessionHours()) * time.Hour
	if mfaPending {
		ttl = 5 * time.Minute
	}
	ss := store.Session{UserID: u.ID, CSRF: csrf, MFAPending: mfaPending, ExpiresAt: time.Now().Add(ttl).Unix()}
	if !mfaPending {
		ss.ReauthAt = time.Now().Unix() // a fresh sign-in counts as a recent confirmation
	}
	err := s.store.CreateSession(r.Context(), secure.Hash(token), ss, s.clientIP(r), truncate(r.UserAgent(), 255))
	if err != nil {
		return "", err
	}
	s.setSessionCookie(w, r, token, int(ttl.Seconds()))
	return csrf, nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		CaptchaID string `json:"captcha_id"`
		Captcha   string `json:"captcha"`
		Recaptcha string `json:"recaptcha"` // reCAPTCHA v3 token, when the owner turned it on
	}
	if !readJSON(w, r, &in) {
		return
	}
	ip := s.clientIP(r)
	in.Username = strings.TrimSpace(in.Username)
	userKey := "u:" + strings.ToLower(in.Username)
	if ok, wait := s.loginIP.Allowed(ip); !ok {
		writeErr(w, 429, "too many attempts, try again in "+wait.Round(time.Second).String())
		return
	}
	if ok, wait := s.loginUser.Allowed(userKey); !ok {
		writeErr(w, 429, "too many attempts, try again in "+wait.Round(time.Second).String())
		return
	}
	if len(in.Username) > 64 || len(in.Password) > 128 {
		writeErr(w, 401, "invalid username or password")
		return
	}
	needCaptcha := func() bool {
		okIP, _ := s.captchaIP.Allowed(ip)
		okUser, _ := s.captchaUser.Allowed(userKey)
		return !okIP || !okUser
	}
	// A failed reCAPTCHA asks for the image code instead; a typed code is always checked (and skips Google).
	mustType := needCaptcha() || in.Captcha != "" || !s.loginRecaptcha(r, in.Recaptcha)
	if mustType && !s.captchas.Verify(in.CaptchaID, in.Captcha) {
		s.loginIP.Fail(ip)
		msg := "enter the code shown in the image"
		if in.Captcha != "" {
			msg = "the code is wrong, try the new one"
		}
		writeJSON(w, 401, map[string]any{"error": msg, "captcha": true})
		return
	}
	release, ok := s.passwordSlot(w, r)
	if !ok {
		return
	}
	defer release()
	okIP, _ := s.loginIP.Allowed(ip)
	okUser, _ := s.loginUser.Allowed(userKey)
	if !okIP || !okUser {
		writeErr(w, 429, "too many attempts, try again later")
		return
	}
	u, err := s.store.UserByName(r.Context(), in.Username)
	valid := false // unknown and disabled users take as long as everyone else
	if err != nil {
		auth.VerifyDummy(in.Password)
	} else {
		valid = auth.VerifyPassword(in.Password, u.PasswordHash) && !u.Disabled
	}
	if !valid {
		s.loginIP.Fail(ip)
		s.loginUser.Fail(userKey)
		s.captchaIP.Fail(ip)
		s.captchaUser.Fail(userKey)
		s.store.Audit(r.Context(), nil, truncate(in.Username, 64), "auth.login_failed", "", ip)
		s.noteLoginFailed(context.WithoutCancel(r.Context()))
		writeJSON(w, 401, map[string]any{"error": "invalid username or password", "captcha": needCaptcha()})
		return
	}
	if u.TOTPEnabled {
		// The failure counters stay until the code is right: otherwise someone who knows the
		// password could clear them again and again while guessing codes.
		if _, err := s.newSession(w, r, u, true); err != nil {
			internalErr(w, r, err)
			return
		}
		writeJSON(w, 200, map[string]any{"mfa": true})
		return
	}
	s.finishLogin(w, r, u)
}

// newCaptcha issues a login image code (rate limited per IP).
func (s *Server) newCaptcha(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if ok, _ := s.captchaGen.Allowed(ip); !ok {
		writeErr(w, 429, "too many requests")
		return
	}
	s.captchaGen.Fail(ip)
	id, img, ok := s.captchas.New()
	if !ok {
		writeErr(w, 429, "too many requests")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"id": id, "image": img})
}

func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request, u *store.User) {
	userKey := "u:" + strings.ToLower(u.Username)
	s.loginUser.Reset(userKey)
	s.captchaUser.Reset(userKey)
	if _, err := s.newSession(w, r, u, false); err != nil {
		internalErr(w, r, err)
		return
	}
	_ = s.store.TouchLogin(r.Context(), u.ID)
	s.noteLogin(context.WithoutCancel(r.Context()), u, s.clientIP(r)) // before this login is audited
	s.store.Audit(r.Context(), &u.ID, u.Username, "auth.login", "", s.clientIP(r))
	writeJSON(w, 200, map[string]any{"mfa": false})
}

func (s *Server) verify2FA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ip := s.clientIP(r)
	if ok, _ := s.loginIP.Allowed(ip); !ok {
		writeErr(w, 429, "too many attempts")
		return
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		writeErr(w, 401, "session expired, log in again")
		return
	}
	hash := secure.Hash(c.Value)
	sess, err := s.store.SessionByHash(r.Context(), hash)
	if err != nil || !sess.MFAPending {
		writeErr(w, 401, "session expired, log in again")
		return
	}
	u, err := s.store.UserByID(r.Context(), sess.UserID)
	if err != nil || u.Disabled {
		writeErr(w, 401, "session expired, log in again")
		return
	}
	userKey := "u:" + strings.ToLower(u.Username)
	// The attempt is counted before the code is checked, so parallel guesses cannot slip past
	// the limits. finishLogin clears the user's count.
	if !s.loginUser.Take(userKey) {
		writeErr(w, 429, "too many attempts")
		return
	}
	n, err := s.store.AddMFAAttempt(r.Context(), hash)
	if err != nil || n > maxMFAAttempts {
		_ = s.store.DeleteSession(r.Context(), hash)
		writeErr(w, 401, "session expired, log in again")
		return
	}
	if len(in.Code) > 32 || !s.checkSecondFactor(r, u, in.Code) {
		s.loginIP.Fail(ip)
		s.store.Audit(r.Context(), &u.ID, u.Username, "auth.2fa_failed", "", ip)
		// Too many wrong codes end this sign-in: the password must be entered again.
		if n >= maxMFAAttempts {
			_ = s.store.DeleteSession(r.Context(), hash)
			writeErr(w, 401, "session expired, log in again")
			return
		}
		writeErr(w, 401, "invalid code")
		return
	}
	_ = s.store.DeleteSession(r.Context(), hash)
	s.finishLogin(w, r, u)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		hash := secure.Hash(c.Value)
		_ = s.store.DeleteSession(r.Context(), hash)
		s.hub.DisconnectSession(hash)
	}
	s.setSessionCookie(w, r, "", -1)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	c, _ := r.Cookie(sessionCookie)
	sess, err := s.store.SessionByHash(r.Context(), secure.Hash(c.Value))
	if err != nil {
		writeErr(w, 401, "authentication required")
		return
	}
	ids, err := s.allowedSites(r.Context(), u)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	u.SiteIDs = ids
	s.noteHost(r, u.Role)
	left, _ := s.store.RecoveryCodesLeft(r.Context(), u.ID)
	writeJSON(w, 200, map[string]any{"user": u, "permissions": auth.Permissions(u.Role), "csrf": sess.CSRF,
		"must_setup_2fa": s.needs2FA(u), "recovery_codes_left": left, "session_id": sess.ID})
}

func (s *Server) updateMe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
		Theme string `json:"theme"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !validEmail(in.Email) || (in.Theme != "light" && in.Theme != "dark" && in.Theme != "system") {
		writeErr(w, 422, "invalid email or theme")
		return
	}
	u := userFrom(r.Context())
	u.Email, u.Theme = in.Email, in.Theme
	if err := s.store.UpdateProfile(r.Context(), u.ID, u.Email, u.Theme); err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, u)
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := userFrom(r.Context())
	key := "id:" + u.ID
	if ok, wait := s.reauthUser.Allowed(key); !ok {
		writeErr(w, 429, "too many attempts, try again in "+wait.Round(time.Second).String())
		return
	}
	release, ok := s.passwordSlot(w, r)
	if !ok {
		return
	}
	defer release()
	if ok, _ := s.reauthUser.Allowed(key); !ok {
		writeErr(w, 429, "too many attempts, try again later")
		return
	}
	if len(in.Current) > 128 || !auth.VerifyPassword(in.Current, u.PasswordHash) {
		s.reauthUser.Fail(key)
		writeErr(w, 422, "current password is wrong")
		return
	}
	s.reauthUser.Reset(key)
	if err := auth.ValidatePassword(in.New); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	hash, err := auth.HashPassword(in.New)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if err := s.store.SetPassword(r.Context(), u.ID, hash); err != nil {
		internalErr(w, r, err)
		return
	}
	// Sign out other devices.
	cur := r.Context().Value(ctxSessionHash).(string)
	_ = s.store.DeleteUserSessions(r.Context(), u.ID, cur)
	s.hub.DisconnectSessions(u.ID, cur)
	s.audit(r, "auth.password_changed", "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) setup2FA(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if u.TOTPEnabled {
		writeErr(w, 409, "two-factor authentication is already enabled")
		return
	}
	secret := auth.NewTOTPSecret()
	if err := s.store.SetTOTP(r.Context(), u.ID, s.sealer.Seal(secret), false); err != nil {
		internalErr(w, r, err)
		return
	}
	s.totpMu.Lock()
	delete(s.totpLast, u.ID) // used codes of an old authenticator say nothing about the new one
	s.totpMu.Unlock()
	writeJSON(w, 200, map[string]string{"secret": secret, "url": auth.TOTPURL(s.totpIssuer(), u.Username, secret)})
}

func (s *Server) enable2FA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := userFrom(r.Context())
	if u.TOTPEnabled {
		// New recovery codes have their own endpoint, which asks for the password.
		writeErr(w, 409, "two-factor authentication is already enabled")
		return
	}
	key := "id:" + u.ID
	if ok, wait := s.reauthUser.Allowed(key); !ok {
		writeErr(w, 429, "too many attempts, try again in "+wait.Round(time.Second).String())
		return
	}
	secret, err := s.sealer.Open(u.TOTPSecret)
	if u.TOTPSecret == "" || err != nil {
		writeErr(w, 409, "start the setup first")
		return
	}
	// The code is used up here, so it cannot be replayed to sign in.
	if step, ok := auth.VerifyTOTPStep(secret, in.Code); !ok || !s.useTOTPStep(u.ID, step) {
		s.reauthUser.Fail(key)
		writeErr(w, 422, "invalid code")
		return
	}
	if err := s.store.SetTOTP(r.Context(), u.ID, u.TOTPSecret, true); err != nil {
		internalErr(w, r, err)
		return
	}
	codes, hashes := auth.NewRecoveryCodes()
	if err := s.store.SetRecoveryCodes(r.Context(), u.ID, hashes); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "auth.2fa_enabled", "")
	writeJSON(w, 200, map[string]any{"ok": true, "recovery_codes": codes})
}

func (s *Server) disable2FA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := userFrom(r.Context())
	if !u.TOTPEnabled {
		writeErr(w, 409, "two-factor authentication is not enabled")
		return
	}
	if s.settings.Get("require_2fa") == "all" || (s.settings.Get("require_2fa") == "admins" && auth.AllSites(u.Role)) {
		writeErr(w, 409, "two-factor authentication is required for your account")
		return
	}
	if !s.verifyIdentity(w, r, in.Password, in.Code) {
		return
	}
	if err := s.store.SetTOTP(r.Context(), u.ID, "", false); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "auth.2fa_disabled", "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// useTOTPStep rejects a code whose time step was already used by this user (replay).
func (s *Server) useTOTPStep(userID string, step int64) bool {
	s.totpMu.Lock()
	defer s.totpMu.Unlock()
	if s.totpLast[userID] >= step {
		return false
	}
	s.totpLast[userID] = step
	return true
}
