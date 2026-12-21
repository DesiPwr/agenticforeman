package checkoutput

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EventWaited is the event a check that waited on builder commands leaves.
const EventWaited = "check_waited"

// transcriptPoll is how often a waiting check reads a command's transcript
// for its result: transcripts grow large, and a check polls marks far more
// often.
const transcriptPoll = time.Second

// Wait is a check's wait on the builder's shell commands running in its
// worktree: which, and for how long.
type Wait struct {
	Check    string          `json:"check"`
	Ticket   string          `json:"ticket,omitempty"`
	Commands []WaitedCommand `json:"commands"`
	WaitedMS int64           `json:"waited_ms"`
}

// WaitedCommand is one command a check waited on.
type WaitedCommand struct {
	ID      string    `json:"id"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
}

// commands are the builder commands marked running in one directory, as a
// waiting check sees them. A mark whose call the CLI's transcript shows as
// over no longer counts, so a command whose post hook never came holds
// checks for a second or so rather than until its mark is stale.
type commands struct {
	dir    string
	over   map[string]bool      // mark paths whose call is over
	looked map[string]time.Time // when each mark's transcript was last read
}

func newCommands(dir string) *commands {
	return &commands{dir: dir, over: map[string]bool{}, looked: map[string]time.Time{}}
}

// now is the commands still running.
func (c *commands) now() []WaitedCommand {
	var out []WaitedCommand
	for _, path := range fresh(c.dir, staleLook) {
		if c.over[path] {
			continue
		}
		body, err := os.ReadFile(path) //nolint:gosec // G304: a path in afm's own directory.
		if err != nil {
			continue // the command finished meanwhile
		}
		var l look
		// A mark that cannot be read still holds checks, as before marks
		// named their command.
		_ = json.Unmarshal(body, &l)
		if c.ended(path, l) {
			c.over[path] = true
			continue
		}
		id := strings.TrimSuffix(filepath.Base(path), ".json")
		out = append(out, WaitedCommand{ID: id, Command: l.Command, Started: l.Started})
	}
	return out
}

// ended reads l's transcript for its call's result, at most once a
// transcriptPoll.
func (c *commands) ended(path string, l look) bool {
	if l.Transcript == "" || l.ToolUseID == "" || time.Since(c.looked[path]) < transcriptPoll {
		return false
	}
	c.looked[path] = time.Now()
	return callOver(l.Transcript, l.ToolUseID)
}

// callOver says whether the transcript holds the result of tool call id. A
// transcript that cannot be read says nothing, so the mark holds.
func callOver(transcript, id string) bool {
	f, err := os.Open(transcript) //nolint:gosec // G304: the CLI's own transcript, as its hook named it.
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	needle := []byte(id)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	for sc.Scan() {
		if bytes.Contains(sc.Bytes(), needle) && holdsResult(sc.Bytes(), id) {
			return true
		}
	}
	return false
}

// holdsResult says whether one transcript line is a message carrying the
// result of tool call id.
func holdsResult(line []byte, id string) bool {
	var entry struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &entry) != nil {
		return false
	}
	var blocks []struct {
		Type      string `json:"type"`
		ToolUseID string `json:"tool_use_id"`
	}
	if json.Unmarshal(entry.Message.Content, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		if b.Type == "tool_result" && b.ToolUseID == id {
			return true
		}
	}
	return false
}
