package review

import "context"

// reread takes the ticket's criteria as the tracker has them now, keeping
// any change's note for the builder's next fix prompt.
func reread(ctx context.Context, in *Input) {
	if in.Reread == nil {
		return
	}
	criteria, note := in.Reread(ctx)
	in.Criteria = criteria
	in.changed += note
}

// takeChanged is the note of the changes the builder has not been told of.
func takeChanged(in *Input) string {
	note := in.changed
	in.changed = ""
	return note
}
