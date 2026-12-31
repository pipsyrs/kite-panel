package wpremote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/wpkit"
)

// useCode ends every failure of the sign-in way that the connection code gets around.
const useCode = "; use the connection code instead"

const browserUA = "Mozilla/5.0 (X11; Linux x86_64) KitePanel-Connector/1"

var (
	tagRe       = regexp.MustCompile(`<[^>]*>`)
	loginErrRe  = regexp.MustCompile(`(?s)<div[^>]*id="login_error"[^>]*>(.*?)</div>`)
	twoFactorRe = regexp.MustCompile(`(?i)two[-_ ]?factor|2fa|authenticat(?:or|ion) code|wfls-|otp`)
	captchaRe   = regexp.MustCompile(`(?i)recaptcha|hcaptcha|cf-turnstile|captcha`)
	inputRe     = regexp.MustCompile(`<input[^>]*>`)
	valueRe     = regexp.MustCompile(`value=["']([^"']*)["']`)
	activateRe  = regexp.MustCompile(`href=["']([^"']*plugins\.php\?action=activate[^"']*)["']`)
	replaceRe   = regexp.MustCompile(`href=["']([^"']*update\.php\?action=upload-plugin[^"']*overwrite=[^"']*)["']`)
	logoutRe    = regexp.MustCompile(`href=["']([^"']*action=logout[^"']*)["']`)
	codeRe      = regexp.MustCompile(`kp1_[A-Za-z0-9_-]{40,}`)
)

// browser is one signed-in visit of wp-admin.
type browser struct {
	http  *http.Client
	admin *url.URL // .../wp-admin/
}

func plain(s string) string { return clean(html.UnescapeString(tagRe.ReplaceAllString(s, " "))) }

// Install signs in with a user name and password, installs the connector and returns the
// connection code. The password is sent to the website once and kept nowhere.
func (c *Client) Install(ctx context.Context, address, username, password string) (code string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	login, err := loginURL(address)
	if err != nil {
		return "", err
	}
	jar, _ := cookiejar.New(nil)
	b := &browser{http: &http.Client{Transport: c.http.Transport, CheckRedirect: c.http.CheckRedirect, Jar: jar}}
	if err := b.signIn(ctx, login, username, password); err != nil {
		return "", err
	}
	defer b.signOut(context.WithoutCancel(ctx))
	if err := b.install(ctx); err != nil {
		return "", err
	}
	const page = "options-general.php?page=kitepanel"
	_, body, err := b.get(ctx, page)
	if err != nil {
		return "", err
	}
	n := field(body, "_wpnonce")
	if n == "" {
		return "", errors.New("the plugin was installed but does not work" + useCode)
	}
	_, body, err = b.post(ctx, page, "application/x-www-form-urlencoded", strings.NewReader(url.Values{"_wpnonce": {n}, "kitepanel_do": {"code"}}.Encode()))
	if err != nil {
		return "", err
	}
	if code = codeRe.FindString(body); code == "" {
		return "", errors.New("the plugin gave no connection code" + useCode)
	}
	return code, nil
}

// loginURL accepts the sign-in page or only the address of the website.
func loginURL(raw string) (*url.URL, error) {
	base, _, _ := strings.Cut(strings.TrimSpace(raw), "?")
	clean, err := siteURL(base)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(clean)
	if err != nil {
		return nil, err
	}
	p := strings.TrimSuffix(u.Path, "/wp-admin")
	if p == "" || p != u.Path {
		u.Path = p + "/wp-login.php"
	}
	return u, nil
}

func (b *browser) do(req *http.Request) (*http.Response, string, error) {
	req.Header.Set("User-Agent", browserUA)
	res, err := b.http.Do(req)
	if err != nil {
		return nil, "", reason(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, "", reason(err)
	}
	return res, string(body), nil
}

// at is a page of wp-admin; a link in a page may not lead out of it.
func (b *browser) at(ref string) (string, error) {
	u, err := b.admin.Parse(html.UnescapeString(ref))
	if err != nil || u.Scheme != "https" || u.Host != b.admin.Host {
		return "", errors.New("WordPress links to another website" + useCode)
	}
	return u.String(), nil
}

func (b *browser) get(ctx context.Context, ref string) (*http.Response, string, error) {
	return b.send(ctx, http.MethodGet, ref, "", nil)
}

func (b *browser) post(ctx context.Context, ref, typ string, body io.Reader) (*http.Response, string, error) {
	return b.send(ctx, http.MethodPost, ref, typ, body)
}

func (b *browser) send(ctx context.Context, method, ref, typ string, body io.Reader) (*http.Response, string, error) {
	at, err := b.at(ref)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, method, at, body)
	if err != nil {
		return nil, "", err
	}
	if typ != "" {
		req.Header.Set("Content-Type", typ)
	}
	req.Header.Set("Referer", b.admin.String())
	return b.do(req)
}

func (b *browser) signIn(ctx context.Context, login *url.URL, username, password string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, login.String(), nil)
	if err != nil {
		return err
	}
	res, body, err := b.do(req)
	if err != nil {
		return err
	}
	switch {
	case res.StatusCode >= 300 && res.StatusCode < 400:
		to, _ := res.Location()
		if to != nil {
			to.RawQuery = ""
			return fmt.Errorf("the sign-in page sends visitors to %s: use that address", clean(to.String()))
		}
		return errors.New("the sign-in page sends visitors to another address")
	case res.StatusCode != 200 || field(body, "log") == "" && !strings.Contains(body, `name="log"`):
		return fmt.Errorf("there is no WordPress sign-in page at %s%s (answer %d)", login.Host, login.Path, res.StatusCode)
	case captchaRe.MatchString(body):
		return errors.New("the sign-in page asks for a captcha" + useCode)
	}
	form := url.Values{"log": {username}, "pwd": {password}, "wp-submit": {"Log In"}, "testcookie": {"1"}}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, login.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", login.String())
	if res, body, err = b.do(req); err != nil {
		return err
	}
	in := false
	for _, k := range res.Cookies() {
		in = in || strings.HasPrefix(k.Name, "wordpress_logged_in") && k.Value != "" && k.Value != " "
	}
	if !in {
		m := loginErrRe.FindStringSubmatch(body)
		switch {
		case m != nil:
			return errors.New("WordPress refused the sign-in: " + plain(m[1]))
		case twoFactorRe.MatchString(body):
			return errors.New("this user signs in with a second step (2FA)" + useCode)
		}
		return errors.New("WordPress did not accept the sign-in" + useCode)
	}
	base := *login
	base.Path = login.Path[:strings.LastIndex(login.Path, "/")+1] + "wp-admin/"
	if to, err := res.Location(); err == nil && to.Host == login.Host && to.Scheme == "https" {
		if i := strings.Index(to.Path, "/wp-admin/"); i >= 0 {
			base.Path = to.Path[:i] + "/wp-admin/"
		}
	}
	b.admin = &base
	return nil
}

// signOut ends the session, so none stays behind on the website.
func (b *browser) signOut(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, body, err := b.get(ctx, "profile.php"); err == nil {
		if m := logoutRe.FindStringSubmatch(body); m != nil {
			_, _, _ = b.get(ctx, m[1])
		}
	}
}

func (b *browser) install(ctx context.Context) error {
	res, body, err := b.get(ctx, "plugin-install.php?tab=upload")
	if err != nil {
		return err
	}
	n := field(body, "_wpnonce")
	if res.StatusCode != 200 || n == "" || !strings.Contains(body, "pluginzip") {
		return errors.New("this user may not install plugins, or the website does not allow it" + useCode)
	}
	z, err := wpkit.ConnectorZip()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("_wpnonce", n)
	_ = w.WriteField("install-plugin-submit", "Install Now")
	f, err := w.CreateFormFile("pluginzip", "kitepanel-connector.zip")
	if err != nil {
		return err
	}
	_, _ = f.Write(z)
	_ = w.Close()
	if _, body, err = b.post(ctx, "update.php?action=upload-plugin", w.FormDataContentType(), &buf); err != nil {
		return err
	}
	if m := replaceRe.FindStringSubmatch(body); m != nil { // an earlier copy is there
		if _, body, err = b.get(ctx, m[1]); err != nil {
			return err
		}
	}
	m := activateRe.FindStringSubmatch(body)
	if m == nil { // it was active already, or could not be written
		if res, body, err = b.get(ctx, "options-general.php?page=kitepanel"); err == nil && res.StatusCode == 200 && field(body, "_wpnonce") != "" {
			return nil
		}
		return errors.New("WordPress could not install the plugin" + useCode)
	}
	res, _, err = b.get(ctx, m[1])
	if err != nil {
		return err
	}
	if res.StatusCode >= 400 {
		return errors.New("WordPress could not turn the plugin on" + useCode)
	}
	return nil
}

// field is the value of a form's hidden input.
func field(body, name string) string {
	for _, in := range inputRe.FindAllString(body, -1) {
		if strings.Contains(in, `name="`+name+`"`) || strings.Contains(in, `name='`+name+`'`) {
			if m := valueRe.FindStringSubmatch(in); m != nil {
				return html.UnescapeString(m[1])
			}
		}
	}
	return ""
}
