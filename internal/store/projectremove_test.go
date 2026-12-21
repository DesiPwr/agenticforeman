package store

import (
	"context"
	"errors"
	"testing"
)

// A removed project is gone with its history, so its name can be kept
// again; removing one that is not kept is a lookup miss.
func TestDeleteProjectRemovesItAndItsHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if _, err := s.CreateProject(ctx, Project{Name: "argo", Pack: "/p", Options: `{}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateProject(ctx, "argo", 1, "/p2", `{}`, "ann", `[]`); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(ctx, "argo"); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if _, err := s.GetProject(ctx, "argo"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProject after removal: %v, want ErrNotFound", err)
	}
	if err := s.DeleteProject(ctx, "argo"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removing it again: %v, want ErrNotFound", err)
	}
	p, err := s.CreateProject(ctx, Project{Name: "argo", Pack: "/p", Options: `{}`})
	if err != nil || p.Version != 1 {
		t.Fatalf("keeping the name again = %+v, %v", p, err)
	}
	if h, err := s.ListProjectChanges(ctx, "argo"); err != nil || len(h) != 0 {
		t.Fatalf("history of the new argo = %+v, %v; want none of the removed one's", h, err)
	}
}
