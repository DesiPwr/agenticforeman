package pack

import (
	"fmt"
	"strconv"
	"strings"
)

// sizeUnits are the suffixes a size may end in, longest first so "gib" is
// not read as "b". Like Docker's own --memory, k, m and g are binary.
var sizeUnits = []struct {
	suffix string
	shift  uint
}{
	{"kib", 10}, {"mib", 20}, {"gib", 30}, {"tib", 40},
	{"kb", 10}, {"mb", 20}, {"gb", 30}, {"tb", 40},
	{"k", 10}, {"m", 20}, {"g", 30}, {"t", 40},
	{"b", 0},
}

// ParseSize reads a memory size as Docker and Compose write it: "6g",
// "512m", "5.5GiB" or plain bytes. It must be more than zero.
func ParseSize(s string) (int64, error) {
	in := strings.ToLower(strings.TrimSpace(s))
	num, shift := in, uint(0)
	for _, u := range sizeUnits {
		if n, ok := strings.CutSuffix(in, u.suffix); ok {
			num, shift = n, u.shift
			break
		}
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%q is not a size such as \"6g\" or \"512m\"", s)
	}
	return int64(v * float64(int64(1)<<shift)), nil
}
