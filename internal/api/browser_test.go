package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// testUI is a built app: its page carries the placeholder the server fills
// with the browser header's value.
func testUI() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte(`<html><head><meta name="afm-csrf" content="` + csrfPlaceholder + `"></head><body>app</body></html>`)},
		"assets/app.js": {Data: []byte(`console.log("app")`)},
	}
}

// clock is a time a test moves on.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newUIServer(t *testing.T, cfg ServerConfig) *httptest.Server {
	t.Helper()
	cfg.Token = cmpOr(cfg.Token, testToken)
	cfg.Poll = 5 * time.Millisecond
	s, err := NewServer(&fakeBackend{}, cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// browserReq is one call as a browser makes it: no bearer token, the given
// cookies and headers.
type browserReq struct {
	method, path string
	body         string // "{}" when empty
	cookie       *http.Cookie
	headers      map[string]string
	host         string
}

// browserAnswer is what a browser call got back, read in full.
type browserAnswer struct {
	code    int
	header  http.Header
	cookies []*http.Cookie
}

func (b browserReq) do(t *testing.T, ts *httptest.Server) (browserAnswer, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), cmpOr(b.method, http.MethodGet), ts.URL+b.path, strings.NewReader(cmpOr(b.body, "{}")))
	if err != nil {
		t.Fatal(err)
	}
	if b.cookie != nil {
		req.AddCookie(b.cookie)
	}
	for k, v := range b.headers {
		req.Header.Set(k, v)
	}
	if b.host != "" {
		req.Host = b.host
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return browserAnswer{code: resp.StatusCode, header: resp.Header, cookies: resp.Cookies()}, string(body)
}

// signIn asks for a one-time link with the token, as afm ui does, and
// follows it as the browser would, returning the link and the cookie.
func signIn(t *testing.T, ts *httptest.Server) (string, *http.Cookie) {
	t.Helper()
	return signInWith(t, ts, "")
}

// signInWith is signIn with the link request's body, such as who signs in.
func signInWith(t *testing.T, ts *httptest.Server, body string) (string, *http.Cookie) {
	t.Helper()
	got := call(t, ts, http.MethodPost, "/ui/sign-in-links", body)
	if got.code != http.StatusOK {
		t.Fatalf("POST /ui/sign-in-links = %d %s", got.code, got.body)
	}
	var link SignInLink
	if err := json.Unmarshal([]byte(got.body), &link); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp, body := browserReq{path: u.RequestURI()}.do(t, ts)
	if resp.code != http.StatusSeeOther {
		t.Fatalf("sign-in = %d %s, want 303", resp.code, body)
	}
	cs := resp.cookies
	if len(cs) != 1 {
		t.Fatalf("sign-in set %d cookies, want 1", len(cs))
	}
	return link.URL, cs[0]
}

func csrfOf(t *testing.T, page string) string {
	t.Helper()
	_, rest, ok := strings.Cut(page, `name="afm-csrf" content="`)
	if !ok {
		t.Fatalf("page has no afm-csrf meta: %s", page)
	}
	v, _, _ := strings.Cut(rest, `"`)
	return v
}

func TestABinaryWithoutTheUIStillServesTheAPI(t *testing.T) {
	ts := newUIServer(t, ServerConfig{})
	resp, body := browserReq{path: "/"}.do(t, ts)
	if resp.code != http.StatusNotFound || !strings.Contains(body, "UI is missing") || !strings.Contains(body, "make web") {
		t.Fatalf("GET / = %d %q, want 404 saying the UI is missing", resp.code, body)
	}
	if got := call(t, ts, http.MethodGet, "/runs/latest", ""); got.code != http.StatusOK {
		t.Fatalf("GET /runs/latest = %d, want 200", got.code)
	}
	if got := call(t, ts, http.MethodGet, "/server", ""); !strings.Contains(got.body, `"ui":false`) {
		t.Fatalf("GET /server = %s, want ui false", got.body)
	}
}

func TestThePageNeedsASignIn(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	resp, body := browserReq{path: "/"}.do(t, ts)
	if resp.code != http.StatusUnauthorized || !strings.Contains(body, "afm ui") {
		t.Fatalf("GET / signed out = %d %q, want 401 naming afm ui", resp.code, body)
	}
	if strings.Contains(body, "afm-csrf") {
		t.Fatal("a signed-out page must not carry the browser header's value")
	}
	resp, body = browserReq{path: "/assets/app.js"}.do(t, ts)
	if resp.code != http.StatusOK || body != `console.log("app")` {
		t.Fatalf("GET /assets/app.js = %d %q", resp.code, body)
	}
	if resp, _ := (browserReq{path: "/assets/"}).do(t, ts); resp.code != http.StatusNotFound {
		t.Fatalf("GET /assets/ = %d, want 404 rather than a listing", resp.code)
	}
}

func TestSignInSetsAStrictHttpOnlyCookieOnce(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	link, c := signIn(t, ts)
	u, _ := url.Parse(link)
	if u.Hostname() != "127.0.0.1" || u.Path != "/ui/sign-in" {
		t.Fatalf("link = %s, want http://127.0.0.1:<port>/ui/sign-in", link)
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
		t.Fatalf("cookie = %+v, want HttpOnly, SameSite=Strict, Path=/, host-only", c)
	}
	if !strings.HasPrefix(c.Name, "afm_ui_") {
		t.Fatalf("cookie name = %q, want afm_ui_<port>", c.Name)
	}
	resp, _ := browserReq{path: u.RequestURI()}.do(t, ts)
	if resp.code != http.StatusUnauthorized || len(resp.cookies) != 0 {
		t.Fatalf("second use of a link = %d with %d cookies, want 401 and none", resp.code, len(resp.cookies))
	}
	resp, _ = browserReq{path: "/ui/sign-in?code=made-up"}.do(t, ts)
	if resp.code != http.StatusUnauthorized || len(resp.cookies) != 0 {
		t.Fatalf("made-up code = %d, want 401 and no cookie", resp.code)
	}
}

func TestSignInOnlyOn127001(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	got := call(t, ts, http.MethodPost, "/ui/sign-in-links", "")
	var link SignInLink
	_ = json.Unmarshal([]byte(got.body), &link)
	u, _ := url.Parse(link.URL)
	resp, _ := browserReq{path: u.RequestURI(), host: "localhost:" + u.Port()}.do(t, ts)
	if resp.code != http.StatusBadRequest || len(resp.cookies) != 0 {
		t.Fatalf("sign-in on localhost = %d, want 400 and no cookie", resp.code)
	}
}

func TestALinkExpires(t *testing.T) {
	clk := &clock{t: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
	ts := newUIServer(t, ServerConfig{UI: testUI(), Now: clk.now})
	got := call(t, ts, http.MethodPost, "/ui/sign-in-links", "")
	var link SignInLink
	_ = json.Unmarshal([]byte(got.body), &link)
	u, _ := url.Parse(link.URL)
	clk.add(signInCodeTTL + time.Second)
	if resp, _ := (browserReq{path: u.RequestURI()}).do(t, ts); resp.code != http.StatusUnauthorized {
		t.Fatalf("expired link = %d, want 401", resp.code)
	}
}

func TestTheAPIAcceptsTheCookie(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI(), Name: "studio", Version: "v0.1.30"})
	_, c := signIn(t, ts)
	resp, body := browserReq{path: "/runs/latest", cookie: c}.do(t, ts)
	if resp.code != http.StatusOK {
		t.Fatalf("GET /runs/latest with the cookie = %d %s", resp.code, body)
	}
	resp, body = browserReq{path: "/server", cookie: c}.do(t, ts)
	if resp.code != http.StatusOK || !strings.Contains(body, `"name":"studio"`) || !strings.Contains(body, `"version":"v0.1.30"`) || !strings.Contains(body, `"ui":true`) {
		t.Fatalf("GET /server = %d %s", resp.code, body)
	}
	resp, page := browserReq{path: "/", cookie: c}.do(t, ts)
	if resp.code != http.StatusOK || !strings.Contains(page, "app") {
		t.Fatalf("GET / signed in = %d %s", resp.code, page)
	}
	if csrf := csrfOf(t, page); csrf == "" || csrf == csrfPlaceholder {
		t.Fatalf("page csrf = %q, want a value", csrf)
	}
	if resp.header.Get("Content-Security-Policy") == "" || resp.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("page headers = %v, want a CSP and no-store", resp.header)
	}
}

// The built UI inlines its fonts as data: URLs; a font-src without data:
// made every page log a CSP violation.
func TestThePagePolicyAllowsDataFonts(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	_, c := signIn(t, ts)
	resp, _ := browserReq{path: "/", cookie: c}.do(t, ts)
	var fontSrc string
	for d := range strings.SplitSeq(resp.header.Get("Content-Security-Policy"), ";") {
		if f := strings.Fields(d); len(f) > 0 && f[0] == "font-src" {
			fontSrc = strings.TrimSpace(d)
		}
	}
	if !slices.Contains(strings.Fields(fontSrc), "data:") || !slices.Contains(strings.Fields(fontSrc), "'self'") {
		t.Fatalf("page font-src = %q, want 'self' and data:", fontSrc)
	}
}

func TestABrowserPostNeedsThePageHeader(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	_, c := signIn(t, ts)
	_, page := browserReq{path: "/", cookie: c}.do(t, ts)
	csrf := csrfOf(t, page)
	tests := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"no header", nil, http.StatusForbidden},
		{"wrong header", map[string]string{csrfHeader: "guess"}, http.StatusForbidden},
		{"the page's header", map[string]string{csrfHeader: csrf}, http.StatusOK},
		{"another site's origin", map[string]string{csrfHeader: csrf, "Origin": "https://evil.example"}, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, body := browserReq{method: http.MethodPost, path: "/runs/latest/stop", cookie: c, headers: tt.headers}.do(t, ts)
			if resp.code != tt.want {
				t.Fatalf("POST with %s = %d %s, want %d", tt.name, resp.code, body, tt.want)
			}
		})
	}
	// The token needs no page header: afm's own commands are not a browser.
	if got := call(t, ts, http.MethodPost, "/runs/latest/stop", ""); got.code != http.StatusOK {
		t.Fatalf("POST with the token = %d, want 200", got.code)
	}
}

func TestTheCookieIsRefused(t *testing.T) {
	clk := &clock{t: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
	ts := newUIServer(t, ServerConfig{UI: testUI(), Now: clk.now})
	_, c := signIn(t, ts)
	tampered := *c
	tampered.Value = c.Value[:len(c.Value)-1] + "0"
	if tampered.Value == c.Value {
		tampered.Value = c.Value[:len(c.Value)-1] + "1"
	}
	other := newUIServer(t, ServerConfig{UI: testUI(), Token: "another-token"})
	tests := []struct {
		name string
		ts   *httptest.Server
		req  browserReq
	}{
		{"tampered", ts, browserReq{path: "/runs/latest", cookie: &tampered}},
		{"on localhost", ts, browserReq{path: "/runs/latest", cookie: c, host: "localhost:" + portOf(ts)}},
		{"by a server with another token", other, browserReq{path: "/runs/latest", cookie: renamed(c, other)}},
		{"for minting links", ts, browserReq{method: http.MethodPost, path: "/ui/sign-in-links", cookie: c}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if resp, body := tt.req.do(t, tt.ts); resp.code != http.StatusUnauthorized {
				t.Fatalf("= %d %s, want 401", resp.code, body)
			}
		})
	}
	clk.add(sessionTTL + time.Second)
	if resp, _ := (browserReq{path: "/runs/latest", cookie: c}).do(t, ts); resp.code != http.StatusUnauthorized {
		t.Fatalf("expired cookie = %d, want 401", resp.code)
	}
}

func TestACookieOutlivesARestart(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	_, c := signIn(t, ts)
	// A restarted server keeps the token file, and so its sessions; the
	// browser's event stream then reconnects without signing in again.
	s, err := NewServer(&fakeBackend{}, ServerConfig{Token: testToken, UI: testUI()})
	if err != nil {
		t.Fatal(err)
	}
	again := httptest.NewServer(s.Handler())
	t.Cleanup(again.Close)
	if resp, body := (browserReq{path: "/runs/latest", cookie: renamed(c, again)}).do(t, again); resp.code != http.StatusOK {
		t.Fatalf("cookie after restart = %d %s, want 200", resp.code, body)
	}
}

func TestTheEventStreamTakesTheCookie(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	_, c := signIn(t, ts)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/events", nil)
	req.AddCookie(c)
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Body.Close() }()
	if stream.StatusCode != http.StatusOK || stream.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("GET /events with the cookie = %d %s", stream.StatusCode, stream.Header.Get("Content-Type"))
	}
}

func portOf(ts *httptest.Server) string {
	u, _ := url.Parse(ts.URL)
	return u.Port()
}

// renamed is c as the browser would send it to another port's server:
// cookies on 127.0.0.1 are shared by every port, so the name tells them apart.
func renamed(c *http.Cookie, ts *httptest.Server) *http.Cookie {
	out := *c
	out.Name = "afm_ui_" + portOf(ts)
	return &out
}

// A browser answers a decision as the person whose afm ui signed it in,
// and as "afm ui" when the link named nobody, as an older afm ui's did.
func TestABrowserAnswersAsThePersonWhoSignedItIn(t *testing.T) {
	for _, tt := range []struct{ name, link, want string }{
		{"named", `{"by":"Naresh Sethuram"}`, "Naresh Sethuram"},
		{"unnamed", "", browserBy},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			s, err := NewServer(b, ServerConfig{UI: testUI(), Token: testToken, Poll: 5 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			ts := httptest.NewServer(s.Handler())
			t.Cleanup(ts.Close)
			_, c := signInWith(t, ts, tt.link)
			_, page := browserReq{path: "/", cookie: c}.do(t, ts)
			resp, body := browserReq{method: http.MethodPost, path: "/decisions/7/answer", cookie: c, body: `{"option":"2"}`,
				headers: map[string]string{csrfHeader: csrfOf(t, page)}}.do(t, ts)
			if resp.code != http.StatusOK {
				t.Fatalf("answer = %d %s", resp.code, body)
			}
			if got, want := b.lastCall(), "answer 7 2  "+tt.want; got != want {
				t.Fatalf("backend call = %q, want %q", got, want)
			}
		})
	}
}

// A cookie cannot be edited to answer as someone else: the name is signed.
func TestTheSignedInNameCannotBeChanged(t *testing.T) {
	ts := newUIServer(t, ServerConfig{UI: testUI()})
	_, c := signInWith(t, ts, `{"by":"Naresh"}`)
	parts := strings.Split(c.Value, ".")
	if len(parts) != 4 {
		t.Fatalf("cookie %q, want four parts with the name", c.Value)
	}
	parts[2] = base64.RawURLEncoding.EncodeToString([]byte("Pat"))
	forged := *c
	forged.Value = strings.Join(parts, ".")
	if resp, _ := (browserReq{path: "/runs/latest", cookie: &forged}).do(t, ts); resp.code != http.StatusUnauthorized {
		t.Fatalf("forged cookie = %d, want 401", resp.code)
	}
}
