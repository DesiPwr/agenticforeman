# Contract: app commands, project settings history and serialised changes

This version records every project settings change and refuses a change made against a stale
read of the project. Everything else in `internal/app`, `internal/cli` and the API they serve
is unchanged.

## Types (`internal/api`)

```go
type Project struct {
	// ...as before, plus:
	Version int64 `json:"version"` // 1 when created; one more for each settings change kept
}

// ProjectChange is one kept settings change of a project.
type ProjectChange struct {
	ID      int64           `json:"id"`
	Project string          `json:"project"`
	By      string          `json:"by"`
	Changes []SettingChange `json:"changes"` // field, from and to, as SettingsChanged has them
	At      time.Time       `json:"at"`
}
```

## Backend

`api.Backend` changes one method and gains one:

```go
// version is the project's Version the settings were worked out from. A
// project changed since (another version) is refused with an error wrapping
// ErrConflict, and nothing is kept.
SetProjectSettings(ctx context.Context, name string, s Settings, by string, version int64) (Settings, error)

// ProjectHistory lists a project's kept settings changes, oldest first.
// A missing project wraps ErrNotFound.
ProjectHistory(ctx context.Context, name string) ([]ProjectChange, error)
```

`SetProjectSettings` keeps the new options, bumps the version and records the change in the
project's history in one store transaction, whether or not a run is going. A change that
changes nothing keeps nothing and records nothing. Runs this server builds for the project
still get a `settings_changed` event, as before.

## API

| Call | Answer | Errors |
| --- | --- | --- |
| `PUT /projects/{name}/settings` | as before | as before, plus 409 when another change landed between the server's read of the project and its write, so neither change is lost: the caller reads again and resends |
| `GET /projects/{name}/history` | `[]ProjectChange`, oldest first; `[]` with none | 404 no such project |
| `GET /projects`, `GET /projects/{name}` | `Project` gains `version` | as before |

`api.Client` gains `ProjectHistory(ctx, name) ([]ProjectChange, error)`.

## Command line

`afm project history <name>` calls `GET /projects/{name}/history` and prints one line per
change and field: time, who, field, from and to. With none it prints `No changes.`

## Pool errors (`internal/scheduler`)

`Pools.Validate` returns a `*scheduler.PoolError` (text unchanged):

```go
type PoolError struct {
	Role   string // RoleBuilder, RoleQA or RoleReviewer; empty when max_agents is the problem
	Reason string
}
```

`checkPools` in `internal/app` names the setting from `Role` (builders, qa, reviewers, or
max_agents) instead of matching the error text.
