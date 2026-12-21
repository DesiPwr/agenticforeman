package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

func TestUIOpensTheBrowserAtAOneTimeLink(t *testing.T) {
	a, stdout, stderr := apiApp(t, &apiBackend{})
	var opened string
	a.OpenURL = func(_ context.Context, u string) error {
		opened = u
		return nil
	}
	if code := a.Run(context.Background(), []string{"ui"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if !strings.HasPrefix(opened, "http://127.0.0.1:") || !strings.Contains(opened, "/ui/sign-in?code=") {
		t.Fatalf("opened %q, want a sign-in link on 127.0.0.1", opened)
	}
	if !strings.Contains(stdout.String(), "Opened the afm UI") {
		t.Fatalf("stdout %q", stdout.String())
	}
	// The link signs in once: the browser has it, so this second use fails.
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i, want := range []int{http.StatusSeeOther, http.StatusUnauthorized} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, opened, nil)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("use %d of the link = %d, want %d", i+1, resp.StatusCode, want)
		}
	}
}

func TestUIPrintsTheLinkWhenNoBrowserOpens(t *testing.T) {
	a, stdout, stderr := apiApp(t, &apiBackend{})
	a.OpenURL = func(context.Context, string) error { return errors.New("no browser") }
	if code := a.Run(context.Background(), []string{"ui"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "/ui/sign-in?code=") || !strings.Contains(stdout.String(), "within two minutes") {
		t.Fatalf("stdout %q, want the link to open by hand", stdout.String())
	}
}

func TestUITakesAtMostAServerName(t *testing.T) {
	a, _, _ := apiApp(t, &apiBackend{})
	if code := a.Run(context.Background(), []string{"ui", "team", "extra"}); code != exitUsage {
		t.Fatalf("exit %d, want %d", code, exitUsage)
	}
}

// afm ui signs the browser in as the operator, $USER, so what they answer
// in the browser carries their name.
func TestUISignsInAsTheOperator(t *testing.T) {
	var asked api.SignInOptions
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&asked); err != nil {
			t.Errorf("decode the link request: %v", err)
		}
		_, _ = w.Write([]byte(`{"url":"http://127.0.0.1:1/ui/sign-in?code=x"}`))
	}))
	t.Cleanup(ts.Close)
	var stdout, stderr bytes.Buffer
	env := map[string]string{"USER": "naresh"}
	a := App{Stdout: &stdout, Stderr: &stderr, Getenv: func(k string) string { return env[k] },
		Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, cliToken, nil) }}
	if code := a.Run(context.Background(), []string{"ui"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if asked.By != "naresh" {
		t.Fatalf("link asked for %q, want naresh", asked.By)
	}
}
