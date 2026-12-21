package scheduler

import "testing"

func TestBlockingVerdict(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		comment string
		want    bool
	}{
		{"findings block BLOCKING", "<!-- REVIEW-FINDINGS\n{\"status\": \"BLOCKING\", \"must_fix\": []}\n-->", true},
		{"yaml status blocking", "REVIEW-FINDINGS\nstatus: blocking\n", true},
		{"json must_fix not empty", `{"status":"PASS","must_fix":[{"file":"a.go","why":"no test"}]}`, true},
		{"yaml must_fix list", "must_fix:\n  - AC 3 has no test\nshould_fix: []", true},
		{"must_fix count", "must_fix: 2", true},
		{"passing block", "<!-- REVIEW-FINDINGS\n{\"status\": \"PASS\", \"must_fix\": []}\n-->", false},
		{"empty yaml must_fix", "status: ok\nmust_fix: []\n", false},
		{"must_fix zero", "status: ok\nmust_fix: 0\n", false},
		{"no verdict", "Thanks for the PR! Looks good.", false},
		{"empty", "", false},
		{"status nonblocking", `"status": "NON-BLOCKING"`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := blockingVerdict(tt.comment); got != tt.want {
				t.Errorf("blockingVerdict(%q) = %v, want %v", tt.comment, got, tt.want)
			}
		})
	}
}
