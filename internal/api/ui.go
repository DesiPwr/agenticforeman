package api

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"html"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// csrfPlaceholder is what the built page carries where the server writes
// the browser header's value.
const csrfPlaceholder = "__AFM_CSRF__"

// pagePolicy lets the page load only its own files and call only this
// server, and keeps other sites from framing it. Fonts may be data: URLs,
// as the build inlines the small ones into its CSS.
const pagePolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// SignInOptions asks for a sign-in link: By is the person signing in,
// whose name the browser's answers and approvals then carry.
type SignInOptions struct {
	By string `json:"by,omitempty"`
}

// SignInLink is a one-time link that signs a browser in.
type SignInLink struct {
	URL string `json:"url"`
}

// ServerInfo is what the UI shows of the server it talks to. UI is false
// in a binary built without the web app.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	UI      bool   `json:"ui"`
	// Server is its name in the operator's servers.toml, left out for an
	// unnamed one; Servers are the other named servers that are up.
	Server  string       `json:"server,omitempty"`
	Servers []ServerLink `json:"servers"`
	// Release is how the server's release has done since it took it, left
	// out when it has not recorded one.
	Release *ReleaseTrial `json:"release,omitempty"`
}

// ReleaseTrial is how a server's release has done since it took it: runs
// that finished, and runs that ended stalled or on an afm error. A proven
// server on the host reads it before it takes that release.
type ReleaseTrial struct {
	Since    time.Time `json:"since"`
	Finished int       `json:"finished"`
	Failed   int       `json:"failed"`
}

// ServerLink is another named server the UI links to: its name and the
// address of its UI.
type ServerLink struct {
	Name string `json:"name"`
	UI   string `json:"ui"`
}

// routes puts the page and sign-in, which a browser reaches without the
// token, in front of the API.
func (s *Server) routes(apiMux http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.Handle("GET /assets/", s.assets())
	mux.HandleFunc("GET /ui/sign-in", s.signIn)
	mux.Handle("POST /ui/sign-in-links", s.bearerOnly(http.HandlerFunc(s.signInLink)))
	s.joinRoutes(mux)
	mux.Handle("/", s.authorized(apiMux))
	return mux
}

func (s *Server) hasBearer(r *http.Request) bool {
	want := []byte("Bearer " + s.cfg.Token)
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) == 1
}

// bearerOnly refuses a browser: only afm's own commands mint sign-in links.
func (s *Server) bearerOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hasBearer(r) {
			writeJSON(w, http.StatusUnauthorized, errorResponse{Error: "a valid token is required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// authorized lets a call through with the token, or with a signed-in
// browser's cookie; a browser call that changes something also needs the
// page's header.
func (s *Server) authorized(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A machine's call is a machine's however else it is dressed: its
		// key, never the operator's token or a browser's cookie, lets it in.
		if _, _, ok := machineToken(r.Header.Get("Authorization")); ok {
			s.machineCall(w, r, next)
			return
		}
		if s.hasBearer(r) {
			next.ServeHTTP(w, r)
			return
		}
		bs, ok := s.browserSession(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, errorResponse{Error: "a valid token is required"})
			return
		}
		if err := s.checkBrowserCall(r, bs.id); err != nil {
			writeJSON(w, http.StatusForbidden, errorResponse{Error: err.Error()})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), signedInKey{}, bs.by)))
	})
}

// signedInKey keys who signed a browser in, in its calls' contexts.
type signedInKey struct{}

// who is who makes a call: the name the call gives, else the person who
// signed its browser in with afm ui, else "afm ui" as the browser does not
// know its person's name.
func who(r *http.Request, by string) string {
	signedIn, _ := r.Context().Value(signedInKey{}).(string)
	return cmp.Or(strings.TrimSpace(by), signedIn, browserBy)
}

// checkBrowserCall refuses a call another site sent through the browser.
func (s *Server) checkBrowserCall(r *http.Request, id string) error {
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		return errors.New("calls from another site are refused")
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil
	}
	want := []byte(s.browser.csrf(id))
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(csrfHeader)), want) != 1 {
		return errors.New("a browser call needs the page's " + csrfHeader + " header")
	}
	return nil
}

// browserSession returns the session of a signed-in browser's cookie. The
// cookie is only ever set on 127.0.0.1, so a call naming another host, such
// as a rebound DNS name, carries no session even if it carries the cookie.
func (s *Server) browserSession(r *http.Request) (browserSession, bool) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || host != "127.0.0.1" {
		return browserSession{}, false
	}
	c, err := r.Cookie(cookieName(port))
	if err != nil {
		return browserSession{}, false
	}
	return s.browser.session(c.Value)
}

// cookieName holds the port: cookies on 127.0.0.1 go to every port, so two
// servers on one machine must not overwrite each other's.
func cookieName(port string) string {
	return "afm_ui_" + port
}

func (s *Server) signInLink(w http.ResponseWriter, r *http.Request) {
	_, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "the request names no port"})
		return
	}
	var o SignInOptions
	if !decode(w, r, &o) {
		return
	}
	code, err := s.browser.newCode(strings.TrimSpace(o.By))
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", port), Path: "/ui/sign-in", RawQuery: url.Values{"code": {code}}.Encode()}
	writeJSON(w, http.StatusOK, SignInLink{URL: u.String()})
}

// signIn swaps a one-time code for the session cookie, then sends the
// browser to the app, so the code leaves the address bar at once.
func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || host != "127.0.0.1" {
		writePage(w, http.StatusBadRequest, "Open afm at 127.0.0.1", "Sign in through the link afm ui opens, at 127.0.0.1.")
		return
	}
	by, ok := s.browser.useCode(r.URL.Query().Get("code"))
	if !ok {
		writePage(w, http.StatusUnauthorized, "This link has expired", "Each link from afm ui signs in once, within two minutes. Run afm ui again.")
		return
	}
	value, err := s.browser.newSession(by)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	// Not Secure: afm serves plain HTTP on loopback, where a Secure cookie
	// is not kept by every browser. HttpOnly and SameSite=Strict are set.
	//nolint:gosec // G124: see above
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName(port),
		Value:    value,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) index() ([]byte, bool) {
	if s.cfg.UI == nil {
		return nil, false
	}
	b, err := fs.ReadFile(s.cfg.UI, "index.html")
	return b, err == nil
}

// page is the app, with the browser header's value written in; a browser
// not signed in gets a page saying how to sign in instead.
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	idx, ok := s.index()
	if !ok {
		writePage(w, http.StatusNotFound, "The UI is missing from this build",
			"This afm was built without its web app. Build it with make web, then make build. The API still answers here.")
		return
	}
	bs, ok := s.browserSession(r)
	if !ok {
		cmd := html.EscapeString(strings.TrimSpace("afm ui " + s.cfg.Server))
		writePage(w, http.StatusUnauthorized, "Sign in with "+cmd,
			"Run "+cmd+" on this machine. It opens this page with a one-time link that signs the browser in.")
		return
	}
	w.Header().Set("Content-Security-Policy", pagePolicy)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	//nolint:gosec // G705: the page is afm's own build and the value is hex from an HMAC
	_, _ = w.Write(bytes.ReplaceAll(idx, []byte(csrfPlaceholder), []byte(s.browser.csrf(bs.id))))
}

// assets serves the app's built files. They hold no secrets, so a browser
// fetches them before signing in; directories are not listed.
func (s *Server) assets() http.Handler {
	if s.cfg.UI == nil {
		return http.NotFoundHandler()
	}
	files := http.FileServerFS(s.cfg.UI)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		files.ServeHTTP(w, r)
	})
}

func (s *Server) serverInfo(w http.ResponseWriter, r *http.Request) {
	_, ok := s.index()
	others := []ServerLink{}
	if s.cfg.Servers != nil {
		others = append(others, s.cfg.Servers(r.Context())...)
	}
	info := ServerInfo{Name: s.cfg.Name, Version: s.cfg.Version, UI: ok, Server: s.cfg.Server, Servers: others}
	if s.cfg.Release != nil {
		trial, err := s.cfg.Release(r.Context())
		if err != nil {
			s.cfg.Log.Warn("read the release trial", "err", err)
		}
		info.Release = trial
	}
	writeJSON(w, http.StatusOK, info)
}

// writePage is a short page of plain text, for a browser that cannot have
// the app.
func writePage(w http.ResponseWriter, code int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>afm: ` + title +
		`</title></head><body style="font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;color:#111827">` +
		`<h1>` + title + `</h1><p>` + text + `</p></body></html>`))
}
