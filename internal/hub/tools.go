package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// Tool is one hub tool: what MCP lists, plus who may call it and what it
// does.
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema schema `json:"inputSchema"`

	roles []string // nil means every role
	run   func(ctx context.Context, s *Server, args json.RawMessage) (any, error)
}

func (t Tool) allows(role string) bool {
	return t.roles == nil || slices.Contains(t.roles, role)
}

// tools is the whole table, in the order tools/list shows them. Who may call
// what follows docs/design.md (Coordination protocol): a builder cannot
// freeze a contract, and only the architect files questions for a person.
func tools() []Tool {
	return []Tool{
		{Name: "send", Description: "Message an agent, or every agent of a role. kind is info (default), question or blocking; a blocking message keeps its recipient from ending its turn until read.",
			InputSchema: object(str("to", "agent name or role", true), str("body", "the message", true), str("kind", "info, question or blocking", false)),
			run:         with(send)},
		{Name: "inbox", Description: "Read your unread messages, sent to you or to your role. Reading marks them read, except blocking messages, which stay open until you ack them.",
			InputSchema: object(), run: with(inbox)},
		{Name: "ack", Description: "Acknowledge a message once you have acted on it. A blocking message stays open, and keeps you from ending your turn, until you ack it.",
			InputSchema: object(integer("message", "the message id"), str("note", "what you did about it", false)),
			run:         with(ack)},
		{Name: "report", Description: "Tell the conductor how this turn ended: status done or blocked, and a summary.",
			InputSchema: object(str("status", "done or blocked", true), str("summary", "what happened", true)),
			run:         with(report)},
		{Name: "claim", Description: "Ask for a lease to edit inside a surface for your ticket. The surface's owner grants or refuses it, and you get a message with the decision and its reason.",
			InputSchema: object(str("surface", "surface name", true), str("reason", "what you need to change", false)),
			roles:       []string{RoleBuilder, RoleDB}, run: with(claim)},
		{Name: "release", Description: "Return your ticket's granted lease on a surface.",
			InputSchema: object(str("surface", "surface name", true)),
			roles:       []string{RoleBuilder, RoleDB}, run: with(release)},
		{Name: "contract_get", Description: "Read a surface's contract at its frozen version.",
			InputSchema: object(str("surface", "surface name", true)), run: with(contractGet)},
		{Name: "contract_propose", Description: "Propose the next version of a surface's contract: a first draft or a change request.",
			InputSchema: object(str("surface", "surface name", true), str("text", "the whole contract", true)),
			roles:       []string{RoleBuilder}, run: with(contractPropose)},
		{Name: "contract_change", Description: "Ask the architect to change a frozen contract your ticket consumes or produces: what should change and why. You get a message with the decision: an alternative, or a new version you are paused on.",
			InputSchema: object(str("surface", "surface name", true), str("change", "what should change in the contract", true), str("reason", "why your ticket needs it", true)),
			roles:       []string{RoleBuilder}, run: with(contractChange)},
		{Name: "contract_freeze", Description: "Freeze a version of a surface's contract, so consumers build against it.",
			InputSchema: object(str("surface", "surface name", true), integer("version", "the version to freeze")),
			roles:       []string{RoleArchitect}, run: with(contractFreeze)},
		{Name: "contract_refuse", Description: "Refuse a proposed version of a surface's contract, with the reason its author must act on.",
			InputSchema: object(str("surface", "surface name", true), integer("version", "the version to refuse"), str("reason", "what is wrong and what to change", true)),
			roles:       []string{RoleArchitect}, run: with(contractRefuse)},
		{Name: "contract_change_decide", Description: "Decide a request to change a frozen contract. Refuse (accept false) with the alternative as the reason, or accept (accept true) with text, the whole new version, which is frozen at once and pauses every consumer.",
			InputSchema: object(integer("request", "the change request id"), boolean("accept", "true to accept and publish text, false to refuse", true),
				str("reason", "why; when refusing, the alternative the asker should take", true), str("text", "the whole new contract, when accepting", false)),
			roles: []string{RoleArchitect}, run: with(contractChangeDecide)},
		{Name: "grant", Description: "Grant (yes true) or refuse (yes false) a lease request on a surface you own. Granting a surface another ticket holds alone keeps the claim waiting, and afm grants it once the holder lets go. Granting a DB-owned surface gives the ticket a migration id no other ticket in the run has.",
			InputSchema: object(integer("request", "the lease request id"), boolean("yes", "true to grant, false to refuse", true), str("reason", "why", false),
				str("migration", "the migration id or timestamp you give the ticket; required to grant a surface the DB agent owns", false)),
			roles: []string{RoleArchitect, RoleDB}, run: with(grant)},
		{Name: "decide", Description: "Record a decision so later agents and people see it.",
			InputSchema: object(str("question", "what was decided", true), str("answer", "the decision", true), str("reason", "why", false), list("tickets", "tickets it affects")),
			roles:       []string{RoleArchitect}, run: with(decide)},
		{Name: "task_create", Description: "Add a task to the run's shared board. It defaults to open, owned by you, on your ticket.",
			InputSchema: object(str("title", "the task", true), str("ticket", "ticket key", false), str("owner", "agent name", false), str("state", "initial state", false)),
			run:         with(taskCreate)},
		{Name: "task_update", Description: "Change a task's state, and its owner if given.",
			InputSchema: object(integer("id", "task id"), str("state", "new state", true), str("owner", "new owner", false)),
			run:         with(taskUpdate)},
		{Name: "task_list", Description: "List the run's tasks.",
			InputSchema: object(), run: with(taskList)},
		{Name: "ask_human", Description: "File a question for a person. Try the requirements and past decisions first.",
			InputSchema: object(str("question", "one question", true), str("owner", "who can answer it", true)),
			roles:       []string{RoleArchitect}, run: with(askHuman)},
		{Name: "ask_person", Description: "Put a decision you must not make to a person, such as a requirements conflict: the question, the tickets it affects, 2 to 4 options, the one you recommend and why. " +
			"It goes to the operator's inbox. It is filed in the tracker as a question ticket only when you name the requirement it would change (document, version and clause) and set only_product_owner, " +
			"because only the product owner can decide it; the operator can also ask any decision there. Tickets in hold do not start until a person answers; you get a message with the answer.",
			InputSchema: object(str("question", "the question in full, with its context", true),
				str("title", "the question in one line of at most 80 characters, ending with ?, a question ticket's title; required when filed in the tracker and the question is longer", false),
				list("tickets", "tickets it affects"), list("hold", "affected tickets that must wait for the answer"),
				list("options", "2 to 4 options"), integer("recommended", "the option you recommend, numbered from 1"), str("reason", "why you recommend it", true),
				str("kind", "who decides it: product (requirements, scope, behaviour), ticket-request (filing, moving or splitting tickets) "+
					"or operator (the build host, tooling or afm itself); product when left out", false),
				str("requirement_document", "the requirements document the decision would change", false),
				str("requirement_version", "that document's version", false),
				str("requirement_clause", "the clause it would change", false),
				boolean("only_product_owner", "true when only the product owner can decide it, not the operator; needs the requirement named", false),
				objects("actions", "the tracker changes an option makes, which afm applies when a person chooses it, before the held tickets resume: "+
					"criteria moved off a held ticket (from) onto another affected ticket (to) or onto a new ticket (title, description). "+
					"Give every option that files a ticket or moves criteria its actions; quote each criterion word for word", object(
					integer("option", "the option that makes the change, numbered from 1"),
					str("from", "the held ticket the criteria move off; empty when a new ticket only gets criteria of its own", false),
					list("criteria", "the criteria moved, word for word, or the new ticket's criteria"),
					str("to", "an affected ticket that carries the criteria; leave empty with a title to file a new ticket", false),
					str("title", "the new ticket's title, when the change files one", false),
					str("description", "the new ticket's description, what and why", false)))),
			roles: []string{RoleArchitect, RoleDB}, run: with(askPerson)},
		{Name: "ticket_request", Description: "Ask for a follow-up ticket, such as a missing producer, or to move or split one of your ticket's criteria off it. " +
			"A builder's request goes to a person as a decision at once. To move a criterion, give it word for word in criterion and the tickets that should carry it in move_to; " +
			"with no move_to it is split into a new ticket. A new ticket needs its acceptance criteria in criteria, or the request is refused. " +
			"For a producer and its consumer, file the producer first and give its decision number in the consumer's blocked_by. " +
			"When you split a criterion off, say in order which way the new ticket runs relative to your ticket: before (it merges first and blocks yours), " +
			"after (it can only start once yours merges, so yours blocks it) or neither (they are only related); with no order afm links them as related, never as a block. " +
			"Set person_step when the new ticket is a person's step with no code to write, such as running your new command against staging: afm files it for a person and never builds it. " +
			"While the request is open, QA and review do not fail your ticket on that criterion: it waits for the person's answer.",
			InputSchema: object(str("summary", "ticket title", true), str("description", "what and why", false), list("blocks", "tickets the new one blocks"),
				list("criteria", "the new ticket's acceptance criteria, one testable criterion per item; required for a new ticket"),
				list("blocked_by", "tickets that block the new one, such as the producer a consumer needs: a ticket key, or the decision number an earlier ticket_request returned"),
				str("criterion", "one of your ticket's criteria, word for word, to move or split off", false),
				list("clauses", "the requirement clause ids, as your ticket's Requirements section lists them, that the criterion carries and no other criterion of your ticket does: they move with it"),
				list("move_to", "tickets that should carry the criterion instead: a tracker key the tracker can read, or the decision number an earlier ticket_request of yours returned "+
					"for a ticket it files, which the move waits for and then names by its key; any other decision number, such as a question's, is refused"),
				str("proposed_by", "who proposed it: qa, architect or builder", false),
				str("repo", "the repo the new ticket is built in, owner/name, when it is not your ticket's repo; a ticket for a repo this run does not hold stays out of the run", false),
				str("order", "for a split criterion, which way its new ticket runs relative to your ticket: before (the new ticket blocks yours), "+
					"after (yours blocks the new ticket) or neither (related); empty links them as related", false),
				boolean("person_step", "true when the new ticket is a person's step with no code to write: afm files it but never adds it to the run", false)),
			roles: []string{RoleArchitect, RoleBuilder}, run: with(ticketRequest)},
		{Name: "stack_test", Description: "Run one test inside your ticket's stack, where each service answers on localhost at its own port, and get its output and exit status. afm runs it; never run docker yourself.",
			InputSchema: object(str("test", "the test name, such as TestLogin", true), str("package", "the package, such as ./convoy", true)),
			roles:       []string{RoleBuilder, RoleQA, RoleReviewer}, run: with(stackTest)},
		{Name: "run_check", Description: "Run one of the run's checks by name, such as make test, or one test with one of the run's one-test commands, and get its output and whether it passed. " +
			"A run whose tests are in more than one runner names each one-test command, such as go or e2e: give its name in test_command, or leave it empty for the unnamed one. " +
			"repeat runs it that many times, every run however the others went, up to the run's cap, and says how many passed with the first failure's output; afm records each run on your commit, so a criterion asking for N runs in a row is met by that record. " +
			"afm runs it outside your session, however long it takes within the check timeout, and shows its progress on the ticket page. " +
			"Use it rather than running checks or long test runs in your own shell. If you stop waiting, the check goes on: call again to wait for it, or read its result in your inbox.",
			InputSchema: object(str("check", "the check's name, such as make test", false), str("test", "one test's name, such as TestLogin", false),
				str("package", "the test's package, such as ./convoy", false),
				str("test_command", "which named one-test command runs the test, such as e2e; empty for the run's unnamed one", false),
				number("repeat", "how many times to run it, 1 when not given")),
			roles: []string{RoleBuilder}, run: with(runCheck)},
		{Name: "pr_section", Description: "Set or replace a named section of your ticket's pull request description, such as one a requirements review asks for (\"Tickets to file\"). " +
			"You cannot edit the pull request yourself and need no gh pr edit: afm writes the section after your turn, before or with its push, keeping its own sections (Summary, Acceptance criteria and the like), which you cannot replace. " +
			"Calling it again with the same heading replaces every copy of that section, so the description holds it once. Headings inside the text use ### or deeper.",
			InputSchema: object(str("heading", "the section's heading, without the ## marks", true), str("markdown", "the section's text in Markdown", true)),
			roles:       []string{RoleBuilder}, run: with(prSection)},
		{Name: "ci_log", Description: "Read more of the log of a check that failed on your pull request, beyond what the CI fix prompt quotes: a range of lines (numbered as the prompt's notes number them), " +
			"or the lines holding a search text with a few around each, or with neither the log's last lines. You need no gh access: afm keeps the logs of the checks your last CI fix round sent you. " +
			fmt.Sprintf("At most %d lines come back at a time.", ciLogLines),
			InputSchema: object(str("check", "the failed check's name, as the fix prompt gives it", true),
				number("from", "the first line to read, from 1"), number("to", "the last line to read"),
				str("search", "text to find in the log, such as a test's name or \"Error:\"", false)),
			roles: []string{RoleBuilder}, run: with(ciLog)},
	}
}

// with adapts a handler taking typed arguments to the raw JSON MCP sends.
func with[A any](fn func(ctx context.Context, s *Server, a A) (any, error)) func(context.Context, *Server, json.RawMessage) (any, error) {
	return func(ctx context.Context, s *Server, raw json.RawMessage) (any, error) {
		var a A
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("read arguments: %w", err)
		}
		return fn(ctx, s, a)
	}
}

// need returns an error naming the first required argument left empty.
// Arguments come in pairs: name, then value.
func need(pairs ...string) error {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			return fmt.Errorf("argument %s is required", pairs[i])
		}
	}
	return nil
}

// needID returns an error unless id is a positive id.
func needID(name string, id int64) error {
	if id <= 0 {
		return fmt.Errorf("argument %s is required and must be positive", name)
	}
	return nil
}

// schema is the JSON Schema of a tool's arguments.
type schema struct {
	Type       string          `json:"type"`
	Properties map[string]prop `json:"properties"`
	Required   []string        `json:"required,omitempty"`
}

type prop struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Items       *prop  `json:"items,omitempty"`
	// An object's own fields, for a list of objects.
	Properties map[string]prop `json:"properties,omitempty"`
	Required   []string        `json:"required,omitempty"`

	name     string
	required bool
}

func object(props ...prop) schema {
	s := schema{Type: "object", Properties: map[string]prop{}}
	for _, p := range props {
		s.Properties[p.name] = p
		if p.required {
			s.Required = append(s.Required, p.name)
		}
	}
	return s
}

func str(name, desc string, required bool) prop {
	return prop{Type: "string", Description: desc, name: name, required: required}
}

// integer is always required: an id or a version has no sensible default.
func integer(name, desc string) prop {
	return prop{Type: "integer", Description: desc, name: name, required: true}
}

// number is an optional integer, such as a line number, that a tool can do
// without.
func number(name, desc string) prop {
	return prop{Type: "integer", Description: desc, name: name}
}

func boolean(name, desc string, required bool) prop {
	return prop{Type: "boolean", Description: desc, name: name, required: required}
}

func list(name, desc string) prop {
	return prop{Type: "array", Description: desc, Items: &prop{Type: "string"}, name: name}
}

// objects is a list of objects, each with the fields of of.
func objects(name, desc string, of schema) prop {
	return prop{Type: "array", Description: desc, name: name,
		Items: &prop{Type: "object", Properties: of.Properties, Required: of.Required}}
}
