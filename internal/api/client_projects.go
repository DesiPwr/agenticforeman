package api

import (
	"context"
	"net/http"
	"net/url"
)

// Projects returns every kept project.
func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	var ps []Project
	return ps, c.do(ctx, http.MethodGet, "/projects", nil, nil, &ps)
}

// CreateProject keeps a new project.
func (c *Client) CreateProject(ctx context.Context, p Project) (Project, error) {
	var got Project
	return got, c.do(ctx, http.MethodPost, "/projects", nil, p, &got)
}

// Project returns one kept project.
func (c *Client) Project(ctx context.Context, name string) (Project, error) {
	var p Project
	return p, c.do(ctx, http.MethodGet, "/projects/"+url.PathEscape(name), nil, nil, &p)
}

// ProjectSettings returns a project's settings.
func (c *Client) ProjectSettings(ctx context.Context, name string) (Settings, error) {
	var s Settings
	return s, c.do(ctx, http.MethodGet, "/projects/"+url.PathEscape(name)+"/settings", nil, nil, &s)
}

// SetProjectSettings changes the settings named in changes, by their JSON
// names, as by. A refused value comes back as a *FieldError.
func (c *Client) SetProjectSettings(ctx context.Context, name, by string, changes map[string]any) (Settings, error) {
	body := map[string]any{"by": by}
	for k, v := range changes {
		body[k] = v
	}
	var s Settings
	return s, c.do(ctx, http.MethodPut, "/projects/"+url.PathEscape(name)+"/settings", nil, body, &s)
}

// UpdateProject changes the project fields named in changes (repo,
// github_repo, pack, base, checks), as by. A refused value comes back as a
// *FieldError.
func (c *Client) UpdateProject(ctx context.Context, name, by string, changes map[string]any) (Project, error) {
	body := map[string]any{"by": by}
	for k, v := range changes {
		body[k] = v
	}
	var p Project
	return p, c.do(ctx, http.MethodPut, "/projects/"+url.PathEscape(name), nil, body, &p)
}

// DeleteProject removes a kept project, as by.
func (c *Client) DeleteProject(ctx context.Context, name, by string) error {
	return c.do(ctx, http.MethodDelete, "/projects/"+url.PathEscape(name), url.Values{"by": {by}}, nil, nil)
}

// ProjectHistory returns a project's kept settings changes, oldest first.
func (c *Client) ProjectHistory(ctx context.Context, name string) ([]ProjectChange, error) {
	var h []ProjectChange
	return h, c.do(ctx, http.MethodGet, "/projects/"+url.PathEscape(name)+"/history", nil, nil, &h)
}

// TicketAgents returns a ticket's agent sessions in a run.
func (c *Client) TicketAgents(ctx context.Context, run RunRef, key string) ([]AgentSession, error) {
	var as []AgentSession
	return as, c.do(ctx, http.MethodGet, "/tickets/"+url.PathEscape(key)+"/agents", runQuery(run), nil, &as)
}

// TicketTracker returns a run's ticket as its tracker has it now.
func (c *Client) TicketTracker(ctx context.Context, run RunRef, key string) (TrackerTicket, error) {
	var t TrackerTicket
	return t, c.do(ctx, http.MethodGet, "/tickets/"+url.PathEscape(key)+"/tracker", runQuery(run), nil, &t)
}

// AgentOutput returns a page of what an agent session wrote and called.
func (c *Client) AgentOutput(ctx context.Context, session string, p Page) (OutputPage, error) {
	var out OutputPage
	return out, c.do(ctx, http.MethodGet, "/agents/"+url.PathEscape(session)+"/output", p.query(), nil, &out)
}

// RunLog returns a page of the server's log lines for a run that pass f.
func (c *Client) RunLog(ctx context.Context, run RunRef, p Page, f LogFilter) (LogPage, error) {
	var lp LogPage
	return lp, c.do(ctx, http.MethodGet, "/runs/"+run.String()+"/log", f.query(p.query()), nil, &lp)
}
