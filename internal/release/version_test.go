package release

import "testing"

func TestIsRelease(t *testing.T) {
	tests := map[string]bool{
		"v0.1.0": true, "v1.20.3": true,
		"v0.0.0-20261126043912-33cb741d8fd9":       false,
		"v0.0.0-20261126043912-33cb741d8fd9+dirty": false,
		"v0.1.0+dirty": false, "v0.1.0-rc1": false,
		"devel": false, "": false, "0.1.0": false, "v0.1": false, "v01.2.3": false,
	}
	for v, want := range tests {
		if got := IsRelease(v); got != want {
			t.Errorf("IsRelease(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestNewer(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"v0.10.0", "v0.9.0", true},
		{"v1.0.0", "v0.99.99", true},
		{"v0.2.1", "v0.2.0", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.1.0", "v0.2.0", false},
		{"v0.1.0", "devel", true}, // anything released beats a dev build
	}
	for _, tt := range tests {
		if got := Newer(tt.a, tt.b); got != tt.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestLatest(t *testing.T) {
	got, ok := Latest([]string{"v0.2.0", "v0.10.0", "v0.9.1", "v0.11.0-rc1", "junk", "v0.3.0"})
	if !ok || got != "v0.10.0" {
		t.Errorf("Latest = %q, %v; want v0.10.0", got, ok)
	}
	if _, ok := Latest([]string{"junk", "v1"}); ok {
		t.Error("Latest found a release among none")
	}
}
