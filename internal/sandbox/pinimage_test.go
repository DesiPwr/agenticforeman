package sandbox

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	firstID  = "sha256:0a1d2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8"
	firstPin = "afm-pin/afm17-dev-1:0a1d2b3c4d5e"
	secondID = "sha256:beef00112233445566778899aabbccddeeff00112233445566778899aabbccdd"
)

func runnerImages(t *testing.T, m *Manager, sb Sandbox) (string, string) {
	t.Helper()
	gen, err := os.ReadFile(m.composeFile(sb.Project))
	if err != nil {
		t.Fatal(err)
	}
	cfg := decode(t, string(gen))
	ns, _ := service(t, cfg, nsService)["image"].(string)
	check, _ := service(t, cfg, checkService)["image"].(string)
	return ns, check
}

// A stack keeps the check-runner image it started with: afm tags that image
// with a tag of its own and the stack names the tag, so rebuilding the
// runner's tag neither changes the image a running stack's checks
// take nor lets docker remove it, and compose never takes a bare ID for an
// image to pull.
func TestAStackPinsItsRunnerToATagOfItsOwn(t *testing.T) {
	d := &fakeDocker{config: sampleConfig, imageID: firstID}
	m, sb := runnerManager(t, d, &recorder{})
	if got := d.tags[firstPin]; got != firstID {
		t.Fatalf("tags = %v, want %s on %s", d.tags, firstPin, firstID)
	}
	ns, check := runnerImages(t, m, sb)
	for _, image := range []string{ns, check} {
		if image != firstPin {
			t.Errorf("runner image = %s, want the pin tag %s", image, firstPin)
		}
		if strings.HasPrefix(image, "sha256:") {
			t.Errorf("runner image %s is a bare ID, which compose reads as an image to pull", image)
		}
	}
}

// Tearing a stack down for good removes afm's pin tags for its project, and
// no other tag: another ticket's pin and the runner's own tag stay.
func TestTeardownRemovesOnlyTheStacksOwnPinTags(t *testing.T) {
	for _, tt := range []struct {
		name     string
		teardown func(ctx context.Context, m *Manager, sb Sandbox) error
	}{
		{"ready", func(ctx context.Context, m *Manager, sb Sandbox) error { return m.Ready(ctx, sb) }},
		{"dropped", func(ctx context.Context, m *Manager, sb Sandbox) error { _, err := m.Fail(ctx, sb); return err }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := &fakeDocker{config: sampleConfig, imageID: firstID}
			m, sb := runnerManager(t, d, &recorder{})
			d.tags["afm-pin/afm17-dev-12:0a1d2b3c4d5e"] = firstID
			d.tags["golang:1.25"] = firstID
			if err := tt.teardown(context.Background(), m, sb); err != nil {
				t.Fatal(err)
			}
			if _, ok := d.tags[firstPin]; ok {
				t.Errorf("pin tag %s left after teardown: %v", firstPin, d.tags)
			}
			for _, keep := range []string{"afm-pin/afm17-dev-12:0a1d2b3c4d5e", "golang:1.25"} {
				if _, ok := d.tags[keep]; !ok {
					t.Errorf("teardown removed %s, a tag this stack did not make", keep)
				}
			}
		})
	}
}

// A docker that cannot say the image's ID leaves the stack on its tag, as
// before, so an image still to be pulled starts, and tags nothing.
func TestAStackWithNoImageIDKeepsTheTag(t *testing.T) {
	d := &fakeDocker{config: sampleConfig}
	m, sb := runnerManager(t, d, &recorder{})
	if _, got := runnerImages(t, m, sb); got != "golang:1.25" {
		t.Errorf("check runner image = %v, want golang:1.25", got)
	}
	if len(d.tags) != 0 {
		t.Errorf("tags = %v, want none for an image docker cannot name", d.tags)
	}
}

// A stack whose pinned image is gone anyway, removed by hand, or pinned by a
// bare ID by an older afm, is pinned again to the runner's image now at its
// next check, which runs, and the check's record says the image changed.
func TestACheckRepinsAStackWhoseImageIsGone(t *testing.T) {
	for _, tt := range []struct{ name, pinned string }{
		{"pin tag removed", firstPin},
		{"bare ID from before", firstID},
	} {
		t.Run(tt.name, func(t *testing.T) { checkRepin(t, tt.pinned) })
	}
}

func checkRepin(t *testing.T, pinned string) {
	t.Helper()
	d := &fakeDocker{config: sampleConfig, imageID: firstID, checkOut: "ok"}
	rec := &recorder{}
	m, sb := runnerManager(t, d, rec)
	if pinned == firstID {
		rewriteRunnerImage(t, m, sb, firstID)
	}
	delete(d.tags, firstPin)
	d.gone = map[string]bool{pinned: true}
	d.images = map[string]string{"golang:1.25": secondID}

	rc, err := m.StackCheck(context.Background(), sb.Key, "unit", "go test ./...", "gate", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := "afm-pin/afm17-dev-1:beef00112233"
	if ns, check := runnerImages(t, m, sb); ns != want || check != want {
		t.Errorf("runner images = %s, %s; want both repinned to %s", ns, check, want)
	}
	if d.tags[want] != secondID {
		t.Errorf("tags = %v, want %s on %s", d.tags, want, secondID)
	}
	if !rc.Passed {
		t.Errorf("check = %+v, want it to run and pass", rc)
	}
	var got CheckRun
	rec.last(t, EventStackCheck, &got)
	if !strings.Contains(got.ImageChanged, pinned) || !strings.Contains(got.ImageChanged, want) {
		t.Errorf("recorded image change = %q, want it to name %s and %s", got.ImageChanged, pinned, want)
	}
	if !strings.Contains(got.Output, got.ImageChanged) {
		t.Errorf("check output = %q, want it to say the image changed", got.Output)
	}
}

// A stack whose pinned image is still there is left as it is.
func TestACheckLeavesAStackWhoseImageIsThere(t *testing.T) {
	d := &fakeDocker{config: sampleConfig, imageID: firstID, checkOut: "ok"}
	rec := &recorder{}
	m, sb := runnerManager(t, d, rec)
	d.images = map[string]string{"golang:1.25": secondID}
	if _, err := m.StackCheck(context.Background(), sb.Key, "unit", "go test ./...", "gate", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, got := runnerImages(t, m, sb); got != firstPin {
		t.Errorf("check runner image = %s, want %s kept", got, firstPin)
	}
	var got CheckRun
	rec.last(t, EventStackCheck, &got)
	if got.ImageChanged != "" {
		t.Errorf("recorded image change = %q, want none", got.ImageChanged)
	}
}

// rewriteRunnerImage names image as the stack's runner image, as a compose
// file written by an older afm did with a bare ID.
func rewriteRunnerImage(t *testing.T, m *Manager, sb Sandbox, image string) {
	t.Helper()
	path := m.composeFile(sb.Project)
	gen, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.ReplaceAll(string(gen), `"`+firstPin+`"`, `"`+image+`"`)
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
}
