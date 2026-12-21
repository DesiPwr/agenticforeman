package checkproc

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// relay copies what a check prints from pipes afm holds to the writers its
// caller gave. exec copies to a non-file writer itself and its Wait waits
// for that copy to end, which a child left holding the output never lets
// happen; giving the check the pipes' files instead lets Wait return when
// the script ends, and the copy ends once the group is stopped.
type relay struct {
	pipes []pipe
}

type pipe struct {
	r, w *os.File
	done chan struct{}
}

// relayOutput points cmd's stdout and stderr, when they are writers other
// than files, at pipes copied to them, one pipe where both are the same.
func relayOutput(cmd *exec.Cmd) (*relay, error) {
	rl := &relay{}
	same := cmd.Stdout != nil && sameWriter(cmd.Stdout, cmd.Stderr)
	var err error
	if cmd.Stdout, err = rl.add(cmd.Stdout); err != nil {
		return nil, err
	}
	if same {
		cmd.Stderr = cmd.Stdout
		return rl, nil
	}
	if cmd.Stderr, err = rl.add(cmd.Stderr); err != nil {
		rl.abandon()
		return nil, err
	}
	return rl, nil
}

// add returns the writer the check gets in place of w.
func (rl *relay) add(w io.Writer) (io.Writer, error) {
	if _, isFile := w.(*os.File); w == nil || isFile {
		return w, nil
	}
	r, pw, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("make a pipe for a check's output: %w", err)
	}
	p := pipe{r: r, w: pw, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		_, _ = io.Copy(w, r)
	}()
	rl.pipes = append(rl.pipes, p)
	return pw, nil
}

// started closes afm's copies of the pipes' write ends, which the check
// now holds, so a copy ends once every process of the check has.
func (rl *relay) started() {
	for _, p := range rl.pipes {
		_ = p.w.Close()
	}
}

// drain waits up to within for the copies to end, then stops them, as a
// process that left the check's group can hold a pipe open.
func (rl *relay) drain(within time.Duration) {
	deadline := time.Now().Add(within)
	for _, p := range rl.pipes {
		t := time.NewTimer(time.Until(deadline))
		select {
		case <-p.done:
		case <-t.C:
		}
		t.Stop()
		_ = p.r.Close()
		<-p.done
	}
}

// abandon closes every pipe of a check that never started.
func (rl *relay) abandon() {
	rl.started()
	rl.drain(0)
}

// sameWriter reports whether a and b are one writer. Writers of a type
// that cannot be compared are not.
func sameWriter(a, b io.Writer) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a == b
}
