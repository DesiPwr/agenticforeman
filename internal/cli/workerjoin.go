package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	afmlink "github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// WorkerCredential is what afm worker join keeps on this machine once its
// conductor approves it: the conductor, the machine's name, the key it
// joined with, its request, and the API key the conductor issued it, which
// it sends as api.MachineToken. The file is the owner's alone.
type WorkerCredential struct {
	Conductor   []string `json:"conductor"`
	Fingerprint string   `json:"fingerprint"`
	Machine     string   `json:"machine"`
	RequestID   string   `json:"request_id"`
	MachineKey  string   `json:"machine_key"`
	Key         string   `json:"key,omitempty"`
}

// WorkerCredentialFile is where this machine keeps its credential for the
// conductor with fingerprint, under home (~/.afm/worker by default).
func WorkerCredentialFile(home, fingerprint string) string {
	safe := strings.NewReplacer("/", "_", "+", "-", ":", "_", "=", "").Replace(fingerprint)
	return filepath.Join(home, safe+".json")
}

func saveCredential(path string, c WorkerCredential) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("keep this machine's key: %w", err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("keep this machine's key: %w", err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("keep this machine's key: %w", err)
	}
	return nil
}

type joinFlags struct {
	name           string
	slots          int
	repos, servers csvFlag
	hours          string
	home           string
	key            string
	noWait         bool
	wait, poll     time.Duration
	pings          int
}

func (a App) parseJoin(args []string) (string, joinFlags, error) {
	fs := flag.NewFlagSet("afm worker join", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	host, _ := os.Hostname()
	f := joinFlags{}
	fs.StringVar(&f.name, "name", strings.ToLower(strings.TrimSuffix(host, ".local")), "this machine's name on the conductor")
	fs.IntVar(&f.slots, "slots", 0, "how many tickets it offers to build at once; 0 offers what its figures allow")
	fs.Var(&f.repos, "repos", "the repos it offers to build, a,b; none given offers those it can push to")
	fs.Var(&f.servers, "servers", "the conductor's servers it offers to serve, a,b; none given offers all")
	fs.StringVar(&f.hours, "hours", "", `when it offers to build, such as "Mon-Fri 09:00-18:00", several split by ";"; empty is any time`)
	fs.StringVar(&f.home, "home", "", "where it keeps its key (default ~/.afm/worker)")
	fs.StringVar(&f.key, "key", "", "this machine's key for the link, as afm worker connect takes it (default ~/.afm/link/worker.key)")
	fs.BoolVar(&f.noWait, "no-wait", false, "send the request and return without waiting for the operator")
	fs.DurationVar(&f.wait, "wait", 24*time.Hour, "how long to wait for the operator's answer")
	fs.DurationVar(&f.poll, "poll", 2*time.Second, "how often to read the answer")
	fs.IntVar(&f.pings, "pings", 5, "how many times to try the link to the conductor")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(a.Stderr, "afm worker join: usage: afm worker join <link> [flags]; the conductor's operator gives the link (afm worker link)")
		return "", f, errUsage
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return "", f, errUsage
	}
	if f.home == "" || f.key == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(a.Stderr, "afm worker join: find home directory: %v\n", err)
			return "", f, errUsage
		}
		f.home = cmp.Or(f.home, filepath.Join(home, ".afm", "worker"))
		f.key = cmp.Or(f.key, filepath.Join(home, ".afm", "link", "worker.key"))
	}
	return args[0], f, nil
}

// joinCommand does afm worker join: it checks this machine and the link,
// and with nothing missing asks the conductor to join, then waits for its
// operator's answer and keeps the key an approval issues. With something
// missing it says what and how to fix it, and sends nothing.
func (a App) joinCommand(ctx context.Context, args []string) int {
	raw, f, err := a.parseJoin(args)
	if err != nil {
		return exitUsage
	}
	link, err := workerjoin.ParseLink(raw)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm worker join: %v\n", err)
		return exitUsage
	}
	key, err := workerjoin.NewMachineKey()
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm worker join: %v\n", err)
		return exitFailed
	}
	// The key afm worker connect links with: the request names
	// it, so the link lets this machine in once it is approved.
	linkKey, err := afmlink.LoadOrCreate(f.key)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm worker join: %v\n", err)
		return exitFailed
	}
	prober := workerjoin.Prober(workerjoin.Machine{Home: f.home})
	if a.JoinProber != nil {
		prober = a.JoinProber(f.home)
	}
	conductor := workerjoin.Client{Addresses: link.Addresses}
	o := workerjoin.AskOptions{Name: f.name, Version: a.Version, Hours: f.hours, Key: key, LinkKey: linkKey.PublicKey(), Pings: f.pings,
		Offer: workerjoin.Offer{Slots: f.slots, Repos: f.repos.list, Servers: f.servers.list}}
	rep, asked, err := workerjoin.Ask(ctx, link, prober, conductor, o)
	a.writeChecks(rep)
	if errors.Is(err, workerjoin.ErrNotReady) {
		fmt.Fprintln(a.Stderr, "\nThis machine cannot join yet, and nothing was sent to the conductor:")
		for _, m := range rep.Missing {
			fmt.Fprintf(a.Stderr, "- %s\n  Fix: %s\n", m.What, m.Fix)
		}
		return exitFailed
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm worker join: %v\n", err)
		return exitFailed
	}
	cred := WorkerCredential{Conductor: link.Addresses, Fingerprint: link.Fingerprint, Machine: f.name, RequestID: asked.RequestID, MachineKey: key.String()}
	path := WorkerCredentialFile(f.home, link.Fingerprint)
	if err := saveCredential(path, cred); err != nil {
		fmt.Fprintf(a.Stderr, "afm worker join: %v\n", err)
		return exitFailed
	}
	fmt.Fprintf(a.Stdout, "\nAsked the conductor to join as %s. It waits in the operator's Needs you.\n", f.name)
	if f.noWait {
		return exitOK
	}
	return a.awaitApproval(ctx, conductor, cred, key, path, f)
}

func (a App) awaitApproval(ctx context.Context, c workerjoin.Client, cred WorkerCredential, key workerjoin.MachineKey, path string, f joinFlags) int {
	fmt.Fprintln(a.Stdout, "Waiting for the operator to approve it...")
	ctx, cancel := context.WithTimeout(ctx, f.wait)
	defer cancel()
	approval, secret, err := workerjoin.Wait(ctx, c, cred.RequestID, key, f.poll)
	if errors.Is(err, workerjoin.ErrDeclined) {
		fmt.Fprintf(a.Stderr, "afm worker join: %v\n", err)
		return exitFailed
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm worker join: %v\n", err)
		return exitFailed
	}
	cred.Key = secret
	if err := saveCredential(path, cred); err != nil {
		fmt.Fprintf(a.Stderr, "afm worker join: %v\n", err)
		return exitFailed
	}
	slots := fmt.Sprintf("%d slots", approval.Slots)
	if approval.Slots == 1 {
		slots = "1 slot"
	}
	fmt.Fprintf(a.Stdout, "Approved by %s: %s, repos %s, hours %q. Its key is kept in %s.\n",
		approval.By, slots, listOrNone(approval.Repos), approval.Hours, path)
	return exitOK
}

func (a App) writeChecks(rep workerjoin.Report) {
	fmt.Fprintln(a.Stdout, "Checks:")
	for _, c := range rep.Checks {
		mark := "ok  "
		if !c.OK {
			mark = "MISS"
		}
		fmt.Fprintf(a.Stdout, "  %s %-20s %s\n", mark, c.Name, c.Detail)
	}
}
