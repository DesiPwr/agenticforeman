package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
)

// The architect's replies are checked in code: a reply that is not JSON, or
// names an option it was not offered, is never acted on.

// jsonText takes the JSON out of a reply: the last fenced block if there is
// one, otherwise everything from the first brace to the last.
func jsonText(text string) (string, error) {
	if i := strings.LastIndex(text, "```"); i >= 0 {
		if j := strings.LastIndex(text[:i], "```"); j >= 0 {
			block := text[j+3 : i]
			block = strings.TrimPrefix(block, "json")
			return strings.TrimSpace(block), nil
		}
	}
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return "", errors.New("the reply has no JSON object")
	}
	return text[start : end+1], nil
}

// decodeStrict reads exactly one JSON object into v, refusing unknown fields
// and anything after it.
func decodeStrict(text string, v any) error {
	body, err := jsonText(text)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("the reply is not the JSON asked for: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the reply has more than one JSON value")
	}
	return nil
}

type choicesReply struct {
	Choices  map[string]string   `json:"choices"`
	BuildsOn []string            `json:"builds_on,omitempty"`
	Files    map[string][]string `json:"files,omitempty"`
	Reason   string              `json:"reason"`
}

// checkChoices checks a reply to q: every choice answered with one of its
// options, no other choices, a reason, and builds_on naming only tickets q
// offers, each once.
func checkChoices(q Question, text string) (choicesReply, error) {
	var r choicesReply
	if err := decodeStrict(text, &r); err != nil {
		return choicesReply{}, err
	}
	if strings.TrimSpace(r.Reason) == "" {
		return choicesReply{}, errors.New("the reply gives no reason")
	}
	if err := checkBuildsOn(q, r.BuildsOn); err != nil {
		return choicesReply{}, err
	}
	for name := range r.Files {
		if !slices.Contains(q.FilesFor, name) {
			return choicesReply{}, fmt.Errorf("files names %q, which it was not asked for", name)
		}
	}
	for _, c := range q.Choices {
		v, ok := r.Choices[c.Name]
		if !ok {
			return choicesReply{}, fmt.Errorf("the reply does not answer %q", c.Name)
		}
		if !slices.Contains(c.Options, v) {
			return choicesReply{}, fmt.Errorf("%q for %q is not one of the options %s", v, c.Name, strings.Join(c.Options, ", "))
		}
	}
	if len(r.Choices) != len(q.Choices) {
		return choicesReply{}, errors.New("the reply answers a choice it was not asked")
	}
	return r, nil
}

func checkBuildsOn(q Question, keys []string) error {
	if len(keys) > 0 && len(q.BuildsOnFrom) == 0 {
		return errors.New("the reply names tickets to build on, which it was not asked")
	}
	for i, k := range keys {
		if !slices.Contains(q.BuildsOnFrom, k) {
			return fmt.Errorf("builds_on names %q, which is not one of %s", k, strings.Join(q.BuildsOnFrom, ", "))
		}
		if slices.Contains(keys[:i], k) {
			return fmt.Errorf("builds_on names %s twice", k)
		}
	}
	return nil
}

type surfacesReply struct {
	Surfaces []Surface `json:"surfaces"`
	Reason   string    `json:"reason"`
}

// checkSurfaces checks a proposed surface map: named, unique surfaces, each
// with paths, owned by the architect or the DB agent.
func checkSurfaces(text string) ([]Surface, string, error) {
	var r surfacesReply
	if err := decodeStrict(text, &r); err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(r.Reason) == "" {
		return nil, "", errors.New("the reply gives no reason")
	}
	seen := map[string]bool{}
	for _, s := range r.Surfaces {
		switch {
		case strings.TrimSpace(s.Name) == "":
			return nil, "", errors.New("a surface has no name")
		case seen[s.Name]:
			return nil, "", fmt.Errorf("surface %q is named twice", s.Name)
		case len(s.Paths) == 0:
			return nil, "", fmt.Errorf("surface %q has no paths", s.Name)
		case s.Owner != "" && s.Owner != hub.RoleDB:
			return nil, "", fmt.Errorf("surface %q: owner %q is not empty or %q", s.Name, s.Owner, hub.RoleDB)
		}
		seen[s.Name] = true
	}
	if r.Surfaces == nil {
		r.Surfaces = []Surface{}
	}
	return r.Surfaces, r.Reason, nil
}

// compactJSON is v as one line of JSON, for prompts.
func compactJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // only plain structs and maps are passed
	return strings.TrimSpace(b.String())
}
