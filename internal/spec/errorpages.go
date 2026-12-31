package spec

import (
	"errors"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Error pages replace nginx's own error responses (missing file, upstream down, upload too
// large, WAF block). Responses from the website's code are never replaced.

const (
	ErrorPagesPanel  = "panel"
	ErrorPagesCustom = "custom"
	ErrorPagesOff    = "off"

	// ErrorPageRoot holds default/ and sites/<domain>/, readable by nginx.
	ErrorPageRoot = "/var/lib/kite-agent/errors"
	// ErrorPageURI is the internal location the pages are served from.
	ErrorPageURI = "/_kp_errors/"
	MaxErrorPage = 32 << 10
)

// ErrorCodes are the statuses that get a page, with a neutral title and message.
var ErrorCodes = []int{400, 401, 403, 404, 405, 408, 413, 414, 429, 500, 502, 503, 504}

var errorText = map[int][2]string{
	400: {"Bad request", "The request could not be understood by the server."},
	401: {"Unauthorized", "You need to sign in to view this page."},
	403: {"Forbidden", "You do not have permission to view this page."},
	404: {"Page not found", "The page you are looking for does not exist or has been moved."},
	405: {"Method not allowed", "This kind of request is not allowed here."},
	408: {"Request timeout", "The request took too long. Please try again."},
	413: {"Content too large", "The file or data you sent is larger than this website accepts."},
	414: {"Address too long", "The web address is longer than the server can handle."},
	429: {"Too many requests", "You sent too many requests in a short time. Please wait a moment and try again."},
	500: {"Internal server error", "Something went wrong on the server. Please try again later."},
	502: {"Bad gateway", "The website is not responding right now. Please try again in a moment."},
	503: {"Service unavailable", "The website is temporarily unavailable. Please try again later."},
	504: {"Gateway timeout", "The website took too long to respond. Please try again in a moment."},
}

func validErrorPages(mode string, pages map[string]string) error {
	if !slices.Contains([]string{ErrorPagesPanel, ErrorPagesCustom, ErrorPagesOff}, mode) {
		return errors.New("invalid error page mode")
	}
	for code, body := range pages {
		n, err := strconv.Atoi(code)
		if err != nil || !slices.Contains(ErrorCodes, n) || strconv.Itoa(n) != code {
			return errors.New("invalid error page status code")
		}
		if len(body) > MaxErrorPage {
			return errors.New("an error page may be at most 32 KB")
		}
		if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
			return errors.New("error pages must be UTF-8 text")
		}
	}
	return nil
}

// errorIcons are inline SVG paths (24x24, stroked) that hint at each status.
var errorIcons = map[int]string{
	400: `<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/>`,
	401: `<rect width="18" height="11" x="3" y="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>`,
	403: `<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m14.5 9.5-5 5"/><path d="m9.5 9.5 5 5"/>`,
	404: `<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/><path d="M11 8v3"/><path d="M11 14h.01"/>`,
	405: `<circle cx="12" cy="12" r="10"/><path d="m4.9 4.9 14.2 14.2"/>`,
	408: `<circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/>`,
	413: `<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="M12 12v6"/><path d="m15 15-3-3-3 3"/>`,
	414: `<path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>`,
	429: `<path d="m12 14 4-4"/><path d="M3.34 19a10 10 0 1 1 17.32 0"/>`,
	500: `<path d="M6 10H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2h-2"/><path d="M6 14H4a2 2 0 0 0-2 2v4a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-4a2 2 0 0 0-2-2h-2"/><path d="M6 6h.01"/><path d="M6 18h.01"/><path d="m13 6-4 6h6l-4 6"/>`,
	502: `<path d="m19 5 3-3"/><path d="m2 22 3-3"/><path d="M6.3 20.3a2.4 2.4 0 0 0 3.4 0L12 18l-6-6-2.3 2.3a2.4 2.4 0 0 0 0 3.4Z"/><path d="M7.5 13.5 10 11"/><path d="M10.5 16.5 13 14"/><path d="m12 6 6 6 2.3-2.3a2.4 2.4 0 0 0 0-3.4l-2.6-2.6a2.4 2.4 0 0 0-3.4 0Z"/>`,
	503: `<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/>`,
	504: `<path d="M5 22h14"/><path d="M5 2h14"/><path d="M17 22v-4.172a2 2 0 0 0-.586-1.414L12 12l-4.414 4.414A2 2 0 0 0 7 17.828V22"/><path d="M7 2v4.172a2 2 0 0 0 .586 1.414L12 12l4.414-4.414A2 2 0 0 0 17 6.172V2"/>`,
}

// DefaultErrorPage is the neutral page for a status: no branding, no server name or version,
// no scripts and no external resources.
func DefaultErrorPage(code int) string {
	t := errorText[code]
	if t[0] == "" {
		t = [2]string{"Error", "The request could not be completed."}
	}
	icon := errorIcons[code]
	if icon == "" {
		icon = errorIcons[400]
	}
	tone := "#ffb547" // client errors amber, server errors red
	if code >= 500 {
		tone = "#ff6b81"
	}
	c, title, msg := strconv.Itoa(code), html.EscapeString(t[0]), html.EscapeString(t[1])
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<title>` + c + ` ` + title + `</title>
<style>
:root{color-scheme:dark;--bg:#0b0d17;--card:rgba(255,255,255,.04);--line:rgba(255,255,255,.08);--text:#e8eaf2;--muted:#8b90a7;--a:#7c5cff;--b:#00d4ff;--tone:` + tone + `}
*{margin:0;padding:0;box-sizing:border-box}
html,body{height:100%}
body{font-family:ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,Helvetica,Arial,sans-serif;background:var(--bg);color:var(--text);overflow:hidden;display:flex;align-items:center;justify-content:center;padding:24px}
.blob{position:fixed;border-radius:50%;filter:blur(90px);opacity:.45;z-index:0;animation:float 14s ease-in-out infinite}
.blob.one{width:480px;height:480px;background:var(--a);top:-140px;left:-120px}
.blob.two{width:420px;height:420px;background:var(--b);bottom:-160px;right:-100px;animation-delay:-7s}
@keyframes float{50%{transform:translate(40px,30px) scale(1.08)}}
.grid{position:fixed;inset:0;z-index:0;background-image:linear-gradient(var(--line) 1px,transparent 1px),linear-gradient(90deg,var(--line) 1px,transparent 1px);background-size:48px 48px;-webkit-mask-image:radial-gradient(ellipse at center,#000 20%,transparent 70%);mask-image:radial-gradient(ellipse at center,#000 20%,transparent 70%)}
.card{position:relative;z-index:1;width:100%;max-width:560px;text-align:center;background:var(--card);border:1px solid var(--line);border-radius:24px;padding:48px 36px 36px;-webkit-backdrop-filter:blur(18px);backdrop-filter:blur(18px);box-shadow:0 30px 80px -20px rgba(0,0,0,.6);animation:rise .8s cubic-bezier(.2,.8,.2,1) both}
@keyframes rise{from{opacity:0;transform:translateY(24px)}}
.icon{width:96px;height:96px;margin:0 auto 28px;border-radius:28px;display:grid;place-items:center;color:var(--b);background:linear-gradient(180deg,#1c2033,#141726);border:1px solid var(--line);box-shadow:0 0 0 8px rgba(124,92,255,.06),0 18px 40px -12px var(--a);animation:bob 4s ease-in-out infinite}
.icon svg{width:46px;height:46px;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round;filter:drop-shadow(0 0 10px rgba(0,212,255,.45))}
@keyframes bob{50%{transform:translateY(-6px)}}
.badge{display:inline-flex;align-items:center;gap:8px;font-size:12px;font-weight:600;letter-spacing:.08em;text-transform:uppercase;color:var(--tone);background:color-mix(in srgb,var(--tone) 10%,transparent);border:1px solid color-mix(in srgb,var(--tone) 25%,transparent);padding:6px 12px;border-radius:999px;margin-bottom:18px}
.badge i{width:6px;height:6px;border-radius:50%;background:var(--tone);animation:blink 1s infinite}
@keyframes blink{50%{opacity:.25}}
h1{font-size:clamp(72px,16vw,112px);line-height:1;font-weight:800;letter-spacing:-.04em;background:linear-gradient(135deg,#fff 10%,var(--a) 55%,var(--b));-webkit-background-clip:text;background-clip:text;color:transparent}
h2{font-size:22px;font-weight:700;margin:10px 0}
p{color:var(--muted);line-height:1.65;font-size:15px;max-width:420px;margin:0 auto}
footer{margin-top:28px;padding-top:20px;border-top:1px solid var(--line);font-size:12px;color:#5d627a}
@media (max-width:480px){.card{padding:40px 22px 28px}}
@media (prefers-reduced-motion:reduce){*{animation:none!important}}
</style>
</head>
<body>
<div class="blob one"></div>
<div class="blob two"></div>
<div class="grid"></div>
<main class="card">
<div class="icon" aria-hidden="true"><svg viewBox="0 0 24 24">` + icon + `</svg></div>
<div class="badge"><i></i>` + title + `</div>
<h1>` + c + `</h1>
<h2>` + title + `</h2>
<p>` + msg + `</p>
<footer>Error ` + c + `</footer>
</main>
</body>
</html>
`
}

// Document root

const (
	DefaultDocRoot = "public"
	MaxNginxConf   = 64 << 10
)

var docRootSeg = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)

// ValidDocRoot accepts "." (the website folder itself) or a folder inside it. logs/ and
// tmp/ (PHP sessions, uploads) are never served, and hidden or ".." segments are refused.
func ValidDocRoot(p string) error {
	if p == "." {
		return nil
	}
	segs := strings.Split(p, "/")
	if p == "" || len(segs) > 6 {
		return errors.New("invalid document root")
	}
	for _, seg := range segs {
		if !docRootSeg.MatchString(seg) {
			return errors.New("document root: use folder names with letters, digits, . _ - (no .. or hidden folders)")
		}
	}
	if segs[0] == "logs" || segs[0] == "tmp" {
		return errors.New("document root cannot be the logs or tmp folder")
	}
	return nil
}
