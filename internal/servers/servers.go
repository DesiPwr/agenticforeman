// Package servers names the afm servers an operator runs, in
// ~/.afm/servers.toml, so a command reaches one by its name instead of by
// its address and token file. The names are the operator's own.
package servers

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// ErrUnknown is a server name servers.toml does not hold.
var ErrUnknown = errors.New("unknown server")

// Server is one named server: where it listens and the token file its
// callers read, and, for starting it, its pack, store and environment file.
// Paths are absolute, with ~ expanded.
type Server struct {
	Name      string
	Addr      string
	TokenFile string
	Pack      string
	Store     string
	EnvFile   string
	// FollowEvery is how often the server reads followed documents; zero
	// is afm's default.
	FollowEvery time.Duration
	// PlanAge is how long the server's plans wait for approval before they
	// are superseded; zero is afm's default.
	PlanAge time.Duration
	// Bin is the server's own afm binary, empty for the default one; Channel
	// is how it takes new releases, empty for latest.
	Bin     string
	Channel string
}

// List is the named servers, in name order.
type List []Server

// Path is where the named servers are kept.
func Path(home string) string {
	return filepath.Join(home, ".afm", "servers.toml")
}

// DefaultTokenFile is the token file of the server afm serve starts with no
// flags.
func DefaultTokenFile(home string) string {
	return filepath.Join(home, ".afm", "api.token")
}

// keys are what a [servers.<name>] section may hold.
var keys = []string{"addr", "token_file", "pack", "store", "env_file", "follow_every", "plan_age", "bin", "channel"}

// Load reads the named servers at path. No file is no servers: an operator
// with one server never needs it.
func Load(path, home string) (List, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the operator's own file
	if errors.Is(err, os.ErrNotExist) {
		return List{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	l, err := parse(string(data), home)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

func parse(data, home string) (List, error) {
	tables, err := pack.StringTables(data)
	if err != nil {
		return nil, err //nolint:wrapcheck // Load names the file
	}
	l := List{}
	for section, t := range tables {
		name, ok := strings.CutPrefix(section, "servers.")
		if !ok || name == "" {
			return nil, fmt.Errorf("[%s]: want [servers.<name>] sections only", section)
		}
		s, err := server(name, t, home)
		if err != nil {
			return nil, err
		}
		l = append(l, s)
	}
	slices.SortFunc(l, func(a, b Server) int { return cmp.Compare(a.Name, b.Name) })
	if err := checkBinaries(l, home); err != nil {
		return nil, err
	}
	return l, nil
}

func server(name string, t map[string]string, home string) (Server, error) {
	for k := range t {
		if !slices.Contains(keys, k) {
			return Server{}, fmt.Errorf("server %q: unknown key %q (known: %s)", name, k, strings.Join(keys, ", "))
		}
	}
	if t["addr"] == "" {
		return Server{}, fmt.Errorf("server %q has no addr", name)
	}
	every, err := duration(name, t, "follow_every", "30m")
	if err != nil {
		return Server{}, err
	}
	age, err := duration(name, t, "plan_age", "168h")
	if err != nil {
		return Server{}, err
	}
	if err := checkChannel(name, t["channel"]); err != nil {
		return Server{}, err
	}
	return Server{
		FollowEvery: every,
		PlanAge:     age,
		Name:        name,
		Addr:        t["addr"],
		TokenFile:   cmp.Or(expand(t["token_file"], home), DefaultTokenFile(home)),
		Pack:        expand(t["pack"], home),
		Store:       expand(t["store"], home),
		EnvFile:     expand(t["env_file"], home),
		Bin:         expand(t["bin"], home),
		Channel:     t["channel"],
	}, nil
}

// duration is the server's key read as a duration above zero, zero when
// it is not set; example is one to show when it is not.
func duration(name string, t map[string]string, key, example string) (time.Duration, error) {
	v := t[key]
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("server %q: %s %q: want a duration above zero, such as %s", name, key, v, example)
	}
	return d, nil
}

// expand turns a leading ~ into home.
func expand(path, home string) string {
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}

// Names are the servers' names, in order.
func (l List) Names() []string {
	names := make([]string, len(l))
	for i, s := range l {
		names[i] = s.Name
	}
	return names
}

// Find returns the server called name. A miss names the servers there are,
// so a typo is put right without opening the file.
func (l List) Find(name string) (Server, error) {
	for _, s := range l {
		if s.Name == name {
			return s, nil
		}
	}
	if len(l) == 0 {
		return Server{}, fmt.Errorf("%w %q: no servers are named in ~/.afm/servers.toml", ErrUnknown, name)
	}
	return Server{}, fmt.Errorf("%w %q; known: %s", ErrUnknown, name, strings.Join(l.Names(), ", "))
}

// Target is the server a command calls: its name, empty for the default
// server, its address and its token file.
type Target struct {
	Name      string
	Addr      string
	TokenFile string
}

// Resolve picks the server a command calls. The --server flag names it, or
// else AFM_SERVER; with neither it is the default server. AFM_API_ADDR and
// AFM_API_TOKEN_FILE win over whatever the name gives when they are set, as
// they did before servers had names.
func Resolve(l List, flag string, getenv func(string) string, home string) (Target, error) {
	t := Target{Addr: api.DefaultAddr, TokenFile: DefaultTokenFile(home)}
	if name := cmp.Or(flag, getenv("AFM_SERVER")); name != "" {
		s, err := l.Find(name)
		if err != nil {
			return Target{}, err
		}
		t = Target{Name: s.Name, Addr: s.Addr, TokenFile: s.TokenFile}
	}
	t.Addr = cmp.Or(getenv("AFM_API_ADDR"), t.Addr)
	t.TokenFile = cmp.Or(getenv("AFM_API_TOKEN_FILE"), t.TokenFile)
	return t, nil
}
