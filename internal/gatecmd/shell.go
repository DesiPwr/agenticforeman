package gatecmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// devNull is the one file a gate command may redirect to or from: it holds
// nothing and keeps nothing.
const devNull = "/dev/null"

// nullRedirects may point at /dev/null.
var nullRedirects = []syntax.RedirOperator{
	syntax.RdrOut, syntax.AppOut, syntax.RdrIn, syntax.RdrClob, syntax.RdrAll, syntax.AppAll,
}

// commands reads cmd as the shell would and returns the words of each
// simple command in it, quotes removed. A gate command may join simple
// commands into pipelines and lists, quote words, send stderr to stdout and
// redirect to or from /dev/null; any other shell form could run, read or
// write something the checks on each command never see, so it is refused,
// naming it.
func commands(cmd string) ([][]string, error) {
	f, err := syntax.NewParser().Parse(strings.NewReader(cmd), "")
	if err != nil {
		return nil, fmt.Errorf("afm could not read it as shell: %w", err)
	}
	var out [][]string
	for _, st := range f.Stmts {
		if out, err = stmt(st, out); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, errors.New("it names no command")
	}
	return out, nil
}

// stmt appends the simple commands of s to out.
func stmt(s *syntax.Stmt, out [][]string) ([][]string, error) {
	if s.Background || s.Disown || s.Coprocess {
		return nil, errors.New("it runs a command in the background (&), which afm cannot follow")
	}
	for _, r := range s.Redirs {
		if err := redirect(r); err != nil {
			return nil, err
		}
	}
	switch c := s.Cmd.(type) {
	case *syntax.CallExpr:
		words, err := call(c)
		if err != nil {
			return nil, err
		}
		return append(out, words), nil
	case *syntax.BinaryCmd:
		return binary(c, out)
	case nil:
		return nil, errors.New("it names no command")
	}
	return nil, fmt.Errorf("it uses %s; only plain commands joined by |, &&, || and ; are allowed", form(s.Cmd))
}

// binary appends the simple commands of a list or pipeline to out, refusing
// a pipe into anything but a text command.
func binary(c *syntax.BinaryCmd, out [][]string) ([][]string, error) {
	if c.Op != syntax.AndStmt && c.Op != syntax.OrStmt && c.Op != syntax.Pipe {
		return nil, fmt.Errorf("it joins commands with %s; only |, &&, || and ; are allowed", c.Op)
	}
	out, err := stmt(c.X, out)
	if err != nil {
		return nil, err
	}
	n := len(out)
	if out, err = stmt(c.Y, out); err != nil {
		return nil, err
	}
	if c.Op == syntax.Pipe {
		return out, pipeErr(out[n:])
	}
	return out, nil
}

// textCommands are the commands a pipe may lead into: they only read text
// and print it, so a pipe cannot feed a command that acts on what it reads.
var textCommands = []string{"head", "tail", "wc", "sort", "grep"}

// pipeErr refuses a pipe into any command but a text command.
func pipeErr(cmds [][]string) error {
	for _, words := range cmds {
		if len(words) == 0 || !slices.Contains(textCommands, words[0]) {
			return fmt.Errorf("it pipes into %s; a pipe may lead only into %s", strings.Join(words, " "),
				strings.Join(textCommands, ", "))
		}
	}
	return nil
}

// call is the words of a simple command, refusing one that sets an
// environment variable first.
func call(c *syntax.CallExpr) ([]string, error) {
	if len(c.Assigns) > 0 {
		return nil, errors.New("it sets an environment variable first, which can point git or go at any repo or program")
	}
	words := make([]string, 0, len(c.Args))
	for _, w := range c.Args {
		v, err := word(w)
		if err != nil {
			return nil, err
		}
		words = append(words, v)
	}
	return words, nil
}

// form names a compound command a gate command may not use.
func form(c syntax.Command) string {
	switch c.(type) {
	case *syntax.Subshell:
		return "a subshell ( )"
	case *syntax.Block:
		return "a group { }"
	case *syntax.FuncDecl:
		return "a function"
	case *syntax.IfClause:
		return "an if clause"
	case *syntax.WhileClause:
		return "a while or until loop"
	case *syntax.ForClause:
		return "a for loop"
	case *syntax.CaseClause:
		return "a case clause"
	case *syntax.DeclClause:
		return "a declaration such as export"
	}
	return "a shell form afm does not check"
}

// redirect allows 2>&1 (a stream onto stdout or stderr) and a stream to or from
// /dev/null, and refuses the rest: a file read or written, or a
// here-document.
func redirect(r *syntax.Redirect) error {
	if r.N != nil && !digits(r.N.Value) {
		return fmt.Errorf("it redirects a stream named %s, which is not a number", r.N.Value)
	}
	switch r.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		return fmt.Errorf("it uses a here-document (%s), which afm does not check", r.Op)
	}
	target, err := word(r.Word)
	if err != nil {
		return err
	}
	switch {
	case r.Op == syntax.DplOut && (target == "1" || target == "2"),
		slices.Contains(nullRedirects, r.Op) && target == devNull:
		return nil
	}
	return fmt.Errorf("it redirects %s %s; only 2>&1 and redirects to or from %s are allowed", r.Op, target, devNull)
}

func digits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// word is w as the command will get it, quotes removed, refusing any part
// the shell would expand into something afm has not seen.
func word(w *syntax.Word) (string, error) {
	var b strings.Builder
	for i, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			if err := unquoted(p.Value, i == 0); err != nil {
				return "", err
			}
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", fmt.Errorf("it uses $'...' quoting ($'%s'), which turns escapes into other characters", p.Value)
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			v, err := doubleQuoted(p)
			if err != nil {
				return "", err
			}
			b.WriteString(v)
		default:
			return "", expansionErr(p)
		}
	}
	return b.String(), nil
}

// doubleQuoted is the text inside "...", refusing any expansion or escape.
func doubleQuoted(p *syntax.DblQuoted) (string, error) {
	if p.Dollar {
		return "", errors.New(`it uses $"..." quoting, which the shell translates`)
	}
	var b strings.Builder
	for _, q := range p.Parts {
		lit, ok := q.(*syntax.Lit)
		if !ok {
			return "", expansionErr(q)
		}
		if strings.Contains(lit.Value, `\`) {
			return "", fmt.Errorf("it holds a backslash escape (%s), which afm does not read", lit.Value)
		}
		b.WriteString(lit.Value)
	}
	return b.String(), nil
}

// unquoted refuses an unquoted part of a word the shell would turn into
// something else: a wildcard into paths, a ~ at the start of a word or after
// = or : into a home directory, or a backslash escape into its character.
func unquoted(v string, first bool) error {
	switch {
	case strings.Contains(v, `\`):
		return fmt.Errorf("it holds a backslash escape (%s), which afm does not read", v)
	case strings.ContainsAny(v, "*?[]{}"),
		first && strings.HasPrefix(v, "~"), strings.Contains(v, "=~"), strings.Contains(v, ":~"):
		return fmt.Errorf("it holds a shell wildcard or ~ in an unquoted word (%s), which the shell would turn into paths afm has not checked; quote it", v)
	}
	return nil
}

// expansionErr names a word part whose value only the shell knows.
func expansionErr(p syntax.WordPart) error {
	name := "a shell expansion"
	switch p.(type) {
	case *syntax.CmdSubst:
		name = "command substitution ($() or backticks)"
	case *syntax.ProcSubst:
		name = "process substitution (<() or >())"
	case *syntax.ParamExp:
		name = "parameter expansion ($VAR or ${...})"
	case *syntax.ArithmExp:
		name = "arithmetic expansion ($((...)))"
	case *syntax.ExtGlob:
		name = "an extended glob"
	}
	return fmt.Errorf("it holds %s, whose value afm cannot check", name)
}
