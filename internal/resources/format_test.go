package resources

import "testing"

func TestFormatBytes(t *testing.T) {
	for n, want := range map[int64]string{
		0:          "0 B",
		1023:       "1023 B",
		1024:       "1.0 KiB",
		450 << 20:  "450.0 MiB",
		3 << 29:    "1.5 GiB",
		16 << 30:   "16.0 GiB",
		2048 << 30: "2.0 TiB",
		1 << 52:    "4096.0 TiB",
	} {
		if got := FormatBytes(n); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
