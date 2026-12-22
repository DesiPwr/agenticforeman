package api

import (
	"context"
	"net/http"
	"testing"
)

type repairBackend struct {
	*fakeBackend
	repo string
	got  RepairReleaseOptions
}

func (b *repairBackend) ReleaseRepair(_ context.Context, repo string, o RepairReleaseOptions) (RepairReleaseResult, error) {
	b.repo, b.got = repo, o
	return RepairReleaseResult{Repo: repo, Base: "main", Fix: "BILL-1", By: o.By, Reason: o.Reason}, nil
}

// afm repair release o/r "<reason>" asks the server to release the repo's
// wait for its fix; one with no repo or reason is refused, as is one on a
// server that cannot.
func TestReleaseRepairReleasesTheNamedRepo(t *testing.T) {
	b := &repairBackend{fakeBackend: &fakeBackend{}}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ReleaseRepair(context.Background(), RepairReleaseOptions{Repo: "o/r", Reason: "a gate no ticket can fix", By: "naresh"})
	if err != nil || got.Fix != "BILL-1" || b.repo != "o/r" || b.got.Reason != "a gate no ticket can fix" || b.got.By != "naresh" {
		t.Errorf("ReleaseRepair = %+v, %v; backend got %s %+v", got, err, b.repo, b.got)
	}
	for _, body := range []string{`{"repo": "o/r", "reason": " "}`, `{"repo": " ", "reason": "x"}`} {
		if a := call(t, newTestServer(t, b), "POST", "/repairs/release", body); a.code != http.StatusBadRequest {
			t.Errorf("%s answered %d %s, want 400", body, a.code, a.body)
		}
	}
	if a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/repairs/release", `{"repo": "o/r", "reason": "x"}`); a.code != http.StatusNotFound {
		t.Errorf("a server that cannot release repairs answered %d", a.code)
	}
}
