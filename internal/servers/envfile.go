package servers

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ReadEnvFile reads a server's environment file: KEY=VALUE lines, with an
// optional leading export, quoted or bare values, blank lines and # comments.
// The pairs come back in file order, so a key given twice ends as its last.
func ReadEnvFile(path string) ([][2]string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the operator's own file
	if err != nil {
		return nil, fmt.Errorf("read environment file: %w", err)
	}
	var pairs [][2]string
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return nil, fmt.Errorf("environment file %s line %d: want KEY=VALUE", path, i+1)
		}
		pairs = append(pairs, [2]string{key, unquote(strings.TrimSpace(val))})
	}
	return pairs, nil
}

func unquote(v string) string {
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return v[1 : len(v)-1]
	}
	if s, err := strconv.Unquote(v); err == nil && strings.HasPrefix(v, `"`) {
		return s
	}
	return v
}
