package app

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/webui"
)

func TestServerConfigNamesTheServer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		o    cli.ServeOptions
		host string
		want string
	}{
		{"named", cli.ServeOptions{Name: "studio", Version: "v0.2.0"}, "mac.local", "studio"},
		{"the host's name by default", cli.ServeOptions{Version: "v0.2.0"}, "mac.local", "mac.local"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := serverConfig(tt.o, "tok", nil, tt.host)
			if cfg.Name != tt.want || cfg.Version != "v0.2.0" || cfg.Token != "tok" {
				t.Fatalf("config = %+v, want name %q, version v0.2.0", cfg, tt.want)
			}
			if (cfg.UI == nil) != (webui.Files() == nil) {
				t.Fatal("the server must serve the embedded app when there is one")
			}
		})
	}
}

// The server built here serves whatever make web last built: the app and
// the files its page names, or the page saying the UI is missing.
func TestServeTheEmbeddedUI(t *testing.T) {
	t.Parallel()
	s, err := api.NewServer(&backend{}, serverConfig(cli.ServeOptions{Version: "v1"}, "tok", nil, "h"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	c, err := api.NewClient(ts.URL, "tok", nil)
	if err != nil {
		t.Fatal(err)
	}
	link, err := c.SignInLink(t.Context(), api.SignInOptions{By: "naresh"})
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar}
	code, page := getPage(t, hc, link.URL)
	if webui.Files() == nil {
		if code != http.StatusNotFound || !strings.Contains(page, "UI is missing") {
			t.Fatalf("no web build: GET / = %d %q", code, page)
		}
		return
	}
	if code != http.StatusOK || strings.Contains(page, "__AFM_CSRF__") {
		t.Fatalf("signed in: GET / = %d, csrf filled in: %v", code, !strings.Contains(page, "__AFM_CSRF__"))
	}
	_, rest, ok := strings.Cut(page, `src="/assets/`)
	if !ok {
		t.Fatalf("the page names no script: %s", page)
	}
	script, _, _ := strings.Cut(rest, `"`)
	if code, js := getPage(t, hc, ts.URL+"/assets/"+script); code != http.StatusOK || len(js) < 1000 {
		t.Fatalf("GET the page's script = %d, %d bytes", code, len(js))
	}
}

func getPage(t *testing.T, hc *http.Client, u string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestBrowserCommand(t *testing.T) {
	t.Parallel()
	tests := []struct {
		goos string
		want []string
	}{
		{"darwin", []string{"open", "http://x"}},
		{"linux", []string{"xdg-open", "http://x"}},
		{"windows", []string{"rundll32", "url.dll,FileProtocolHandler", "http://x"}},
	}
	for _, tt := range tests {
		if got := browserCommand(tt.goos, "http://x"); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.goos, got, tt.want)
		}
	}
}

func TestOpenBrowserReportsAFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := openWith(ctx, []string{"afm-no-such-browser", "http://x"}); err == nil {
		t.Fatal("a browser that cannot start: want an error")
	}
}
