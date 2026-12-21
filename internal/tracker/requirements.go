package tracker

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// RequirementsEdit changes the clause ids a ticket's Requirements section
// lists: Remove takes out each listed id, then Add appends each id not
// already there. Removing an id the section lacks changes nothing.
type RequirementsEdit struct {
	Add    []string
	Remove []string
}

// Empty reports whether the edit changes nothing.
func (e RequirementsEdit) Empty() bool { return len(e.Add) == 0 && len(e.Remove) == 0 }

// RequirementsWriter edits a ticket's Requirements section, then reads the
// ticket back and fails unless every Add is there and no Remove is. It is
// apart from Tracker because not every tracker can.
type RequirementsWriter interface {
	EditRequirements(ctx context.Context, key string, e RequirementsEdit) error
}

// RequirementsItems are the clause ids listed under a description's
// Requirements headings: the first word of each list item, so an item that
// names its clause and then quotes it still reads as the id.
func RequirementsItems(desc string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n") {
		if anyHeading.MatchString(line) {
			in = requirementsHeading.MatchString(strings.TrimSpace(line))
			continue
		}
		if id := clauseItem(line); in && id != "" {
			out = append(out, id)
		}
	}
	return out
}

// clauseItem is the id a Requirements list item names, "" for a line that
// is not a list item.
func clauseItem(line string) string {
	if !listItem.MatchString(line) {
		return ""
	}
	fields := strings.Fields(listMark.ReplaceAllString(strings.TrimSpace(line), ""))
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimRight(fields[0], ":,;")
}

// EditRequirements returns desc with e applied to its Requirements
// sections, keeping everything else: removed ids leave every such section,
// added ones join the first after its last item. A description with no
// such section gets one at its end when anything is added.
func EditRequirements(desc string, e RequirementsEdit) string {
	adds := requirementAdds(RequirementsItems(desc), e)
	out, first, at := dropRequirements(strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n"), e.Remove)
	if len(adds) == 0 {
		return strings.Join(out, "\n")
	}
	items := make([]string, len(adds))
	for i, a := range adds {
		items[i] = "* " + a
	}
	if first < 0 {
		return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n\n## Requirements\n\n" + strings.Join(items, "\n") + "\n"
	}
	if at == first {
		// An empty section: its first item goes under the heading, apart
		// from what follows.
		if at < len(out) && strings.TrimSpace(out[at]) == "" {
			at++
		} else {
			items = append([]string{""}, items...)
		}
		if at < len(out) && anyHeading.MatchString(out[at]) {
			items = append(items, "")
		}
	}
	return strings.Join(slices.Concat(out[:at], items, out[at:]), "\n")
}

// requirementAdds are the ids e adds that have, the ids listed now, will
// not keep, each once.
func requirementAdds(have []string, e RequirementsEdit) []string {
	var adds []string
	for _, a := range e.Add {
		kept := slices.Contains(have, a) && !slices.Contains(e.Remove, a)
		if a = strings.TrimSpace(a); a != "" && !kept && !slices.Contains(adds, a) {
			adds = append(adds, a)
		}
	}
	return adds
}

// dropRequirements is lines without the Requirements items naming an id
// in remove. first is the index in out after the first Requirements
// heading, -1 when there is none, and at the index after that section's
// last item.
func dropRequirements(lines, remove []string) (out []string, first, at int) {
	in, inFirst := false, false
	first, at = -1, -1
	for _, line := range lines {
		if anyHeading.MatchString(line) {
			in = requirementsHeading.MatchString(strings.TrimSpace(line))
			out = append(out, line)
			inFirst = in && first < 0
			if inFirst {
				first, at = len(out), len(out)
			}
			continue
		}
		id := clauseItem(line)
		if in && id != "" && slices.Contains(remove, id) {
			continue
		}
		out = append(out, line)
		if inFirst && id != "" {
			at = len(out)
		}
	}
	return out, first, at
}

// ReplaceRequirements returns desc with its Requirements listing ids, in
// order, and nothing else, as a tracker program's set_requirements writes.
func ReplaceRequirements(desc string, ids []string) string {
	return EditRequirements(desc, RequirementsEdit{Remove: RequirementsItems(desc), Add: ids})
}

// CheckRequirementsEdited reports whether ids, read back after e, carry
// every Add and no Remove.
func CheckRequirementsEdited(ids []string, e RequirementsEdit) error {
	for _, a := range e.Add {
		if !slices.Contains(ids, a) {
			return fmt.Errorf("reads back without requirement %s: %w", a, ErrReadBack)
		}
	}
	for _, r := range e.Remove {
		if slices.Contains(ids, r) {
			return fmt.Errorf("reads back still with requirement %s: %w", r, ErrReadBack)
		}
	}
	return nil
}

// EditDescriptionRequirements is EditRequirements for a tracker that keeps
// requirements in the description: it rewrites the Requirements section
// alone and reads the ticket back.
func EditDescriptionRequirements(ctx context.Context, d descriptionEditor, key string, e RequirementsEdit) error {
	t, err := d.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's requirements: %w", key, err)
	}
	if err := d.SetDescription(ctx, key, EditRequirements(t.Description, e)); err != nil {
		return fmt.Errorf("edit %s's requirements: %w", key, err)
	}
	back, err := d.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's requirements: read back: %w", key, err)
	}
	if err := CheckRequirementsEdited(RequirementsItems(back.Description), e); err != nil {
		return fmt.Errorf("edit %s's requirements: %w", key, err)
	}
	return nil
}
