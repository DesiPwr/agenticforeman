package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
)

// recipeBackend fills a run's stack from a recipe, as a pack's does.
type recipeBackend struct {
	*capturingBackend
	err error
}

func (r *recipeBackend) WithRecipe(_ context.Context, o RunOptions) (RunOptions, error) {
	if o.StackImage == "" {
		o.StackImage = "golang:1.25"
	}
	if len(o.Compose) == 0 {
		o.Compose = []string{"/pack/compose.yaml"}
	}
	return o, r.err
}

// A run that overrides only the recipe's in-stack checks has no image of
// its own; the recipe's is what lets it pass.
func TestStartRunChecksOptionsWithTheRecipeFilledIn(t *testing.T) {
	var got RunOptions
	b := &recipeBackend{capturingBackend: &capturingBackend{fakeBackend: &fakeBackend{}, start: &got}}
	o := validRun()
	o.StackChecks = []string{"make e2e"}
	if err := o.Validate(); err == nil {
		t.Fatal("the run's own options pass alone; the test needs them to rely on the recipe")
	}
	if a := call(t, newTestServer(t, b), "POST", "/runs", runBody(t, o)); a.code != http.StatusOK {
		t.Fatalf("POST /runs = %d %s", a.code, a.body)
	}
	if got.StackImage != "golang:1.25" || !slices.Equal(got.StackChecks, []string{"make e2e"}) {
		t.Errorf("started with image %q and checks %q; want the recipe's image and the run's checks", got.StackImage, got.StackChecks)
	}
}

func TestStartRunRefusedWhenItsRecipeCannotBeRead(t *testing.T) {
	b := &recipeBackend{capturingBackend: &capturingBackend{fakeBackend: &fakeBackend{}}, err: fmt.Errorf("pack x: %w", ErrInvalid)}
	if a := call(t, newTestServer(t, b), "POST", "/runs", runBody(t, validRun())); a.code != http.StatusBadRequest {
		t.Fatalf("POST /runs = %d %s, want 400", a.code, a.body)
	}
	if slices.ContainsFunc(b.calls, func(c string) bool { return c == "start Epic" }) {
		t.Error("the run started with a pack that could not be read")
	}
}
