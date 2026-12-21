package workerjoin

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// fakeProber is a machine whose every check passes unless told otherwise.
type fakeProber struct {
	noClaude  bool
	noGitHub  bool
	dockerOff bool
	push      map[string]bool
}

func (p fakeProber) ClaudeLogin(context.Context) error {
	if p.noClaude {
		return errors.New("not logged in")
	}
	return nil
}
func (fakeProber) PlanUsage(context.Context) (float64, error) { return 0.25, nil }
func (p fakeProber) GitHubLogin(context.Context) (string, error) {
	if p.noGitHub {
		return "", errors.New("not logged in")
	}
	return "ann", nil
}
func (p fakeProber) CanPush(_ context.Context, repo string) (bool, error) { return p.push[repo], nil }
func (p fakeProber) DockerMemoryMB(context.Context) (int, error) {
	if p.dockerOff {
		return 0, errors.New("Cannot connect to the Docker daemon")
	}
	return 8192, nil
}
func (fakeProber) MemoryMB(context.Context) (int, error)        { return 32768, nil }
func (fakeProber) CPUs() int                                    { return 8 }
func (fakeProber) DiskFreeMB(context.Context) (int, error)      { return 100000, nil }
func (fakeProber) Connectors(context.Context) ([]string, error) { return []string{"linear"}, nil }

// fakeConductor answers as a conductor with identity id, counting what it
// is sent.
type fakeConductor struct {
	id        Identity
	refuse    error
	submitted []Submission
	hellos    int
}

func (c *fakeConductor) Hello(_ context.Context, _, nonce string) (Hello, error) {
	c.hellos++
	if c.refuse != nil {
		return Hello{}, c.refuse
	}
	return Hello{PublicKey: c.id.PublicKey(), Signature: c.id.Sign(nonce), Version: "v1.0.0",
		Servers: []string{"main"}, Repos: []string{"acme/a", "acme/b"}}, nil
}

func (c *fakeConductor) Submit(_ context.Context, s Submission) (Asked, error) {
	c.submitted = append(c.submitted, s)
	return Asked{RequestID: "r1", State: "asked"}, nil
}

func (c *fakeConductor) Poll(context.Context, string) (Answer, error) {
	return Answer{State: "asked"}, nil
}

func newConductor(t *testing.T) (*fakeConductor, Link) {
	t.Helper()
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return &fakeConductor{id: id}, Link{Addresses: []string{"http://127.0.0.1:1"}, Code: "code", Fingerprint: id.Fingerprint()}
}

func askOptions(t *testing.T) AskOptions {
	t.Helper()
	k, err := NewMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	linkKey, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return AskOptions{Name: "box", Version: "v1.0.0", Key: k, LinkKey: linkKey.PublicKey(), Pings: 3}
}

func TestAskSendsTheRequestWhenEveryCheckPasses(t *testing.T) {
	c, link := newConductor(t)
	p := fakeProber{push: map[string]bool{"acme/a": true}}
	o := askOptions(t)
	rep, asked, err := Ask(context.Background(), link, p, c, o)
	if err != nil {
		t.Fatalf("Ask: %v (%+v)", err, rep.Missing)
	}
	if asked.RequestID != "r1" || len(c.submitted) != 1 {
		t.Fatalf("asked %+v, submitted %d", asked, len(c.submitted))
	}
	// The request names the machine's link key; its API key is sealed to
	// the other.
	req, err := c.submitted[0].JoinRequest()
	if err != nil {
		t.Fatal(err)
	}
	if fp, _ := PublicFingerprint(o.LinkKey); req.PublicKey != o.LinkKey || req.Fingerprint != fp || c.submitted[0].SealTo != o.Key.Public() {
		t.Fatalf("request key %s (%s), seal to %s", req.PublicKey, req.Fingerprint, c.submitted[0].SealTo)
	}
	bad := askOptions(t)
	bad.LinkKey = ""
	c2, link2 := newConductor(t)
	if _, _, err := Ask(context.Background(), link2, p, c2, bad); err == nil || len(c2.submitted) != 0 {
		t.Fatalf("no link key = %v, submitted %d", err, len(c2.submitted))
	}
	if c.hellos != 3 {
		t.Fatalf("pinged the conductor %d times, want 3", c.hellos)
	}
	s := c.submitted[0]
	if s.Code != "code" || !slices.Equal(s.Facts.PushRepos, []string{"acme/a"}) || s.Facts.Loss != 0 {
		t.Fatalf("submission %+v", s)
	}
	req, err = s.JoinRequest()
	if err != nil {
		t.Fatalf("JoinRequest: %v", err)
	}
	// It offers what it can: the repos it can push to, every server.
	if !slices.Equal(req.Repos, []string{"acme/a"}) || !slices.Equal(req.Servers, []string{"main"}) || req.Owner != "ann" || req.Slots < 1 {
		t.Fatalf("join request %+v", req)
	}
	if len(req.Checks) == 0 {
		t.Fatal("the request carries no checks")
	}
}

func TestAskReportsEachMissingPieceAndSendsNothing(t *testing.T) {
	cases := []struct {
		name   string
		prober fakeProber
		word   string // what the missing piece names
		fix    string // what its fix says
	}{
		{"no Claude login", fakeProber{noClaude: true, push: map[string]bool{"acme/a": true}}, "Claude", "claude"},
		{"Docker down", fakeProber{dockerOff: true, push: map[string]bool{"acme/a": true}}, "Docker", "Start Docker"},
		{"no push access", fakeProber{}, "push", "gh auth"},
		{"no GitHub login", fakeProber{noGitHub: true}, "GitHub", "gh auth login"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, link := newConductor(t)
			rep, _, err := Ask(context.Background(), link, tc.prober, c, askOptions(t))
			if !errors.Is(err, ErrNotReady) {
				t.Fatalf("Ask = %v, want ErrNotReady", err)
			}
			if len(c.submitted) != 0 {
				t.Fatalf("sent %d requests with a piece missing", len(c.submitted))
			}
			if !hasMissing(rep, tc.word, tc.fix) {
				t.Fatalf("missing %+v lacks %q with fix %q", rep.Missing, tc.word, tc.fix)
			}
		})
	}
}

func TestAskRefusesAConductorWithAnotherFingerprint(t *testing.T) {
	c, link := newConductor(t)
	fake, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	c.id = fake // the address answers, but not as the conductor the link names
	rep, _, err := Ask(context.Background(), link, fakeProber{push: map[string]bool{"acme/a": true}}, c, askOptions(t))
	if !errors.Is(err, ErrNotReady) || len(c.submitted) != 0 {
		t.Fatalf("Ask = %v with %d sent, want ErrNotReady and nothing sent", err, len(c.submitted))
	}
	if !hasMissing(rep, "fingerprint", "new link") {
		t.Fatalf("missing %+v does not name the fingerprint", rep.Missing)
	}
}

func TestAskSaysWhenTheLinkIsRefused(t *testing.T) {
	c, link := newConductor(t)
	c.refuse = &RefusedError{Message: "this join link was used already; ask the conductor's operator for a new one"}
	rep, _, err := Ask(context.Background(), link, fakeProber{push: map[string]bool{"acme/a": true}}, c, askOptions(t))
	if !errors.Is(err, ErrNotReady) || len(c.submitted) != 0 {
		t.Fatalf("Ask = %v with %d sent", err, len(c.submitted))
	}
	if !hasMissing(rep, "used already", "new one") {
		t.Fatalf("missing %+v", rep.Missing)
	}
}

func hasMissing(r Report, word, fix string) bool {
	for _, m := range r.Missing {
		if strings.Contains(m.What, word) && strings.Contains(m.Fix, fix) {
			return true
		}
	}
	return false
}
