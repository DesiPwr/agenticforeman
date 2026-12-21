# Contributing to AgenticForeman

Thanks for helping. Bug reports, ideas and pull requests are all welcome.

## Reporting a bug or asking for a feature

Open a GitHub issue using one of the templates. For a bug, say what you ran, what you expected and
what happened, and include `afm version`. Never paste tokens, API keys or private repo contents.

Security problems go through a private report instead, see [SECURITY.md](SECURITY.md).

## Building and testing

You need Go (the version in `go.mod`), git, and Node.js with npm for the web UI.

```sh
make            # lint, test and build
make test       # Go tests with the race detector and the coverage check
make web-check  # web UI typecheck, lint and tests
```

Read [CLAUDE.md](CLAUDE.md) for the code conventions, then [docs/handoff.md](docs/handoff.md) and
[docs/design.md](docs/design.md) for how afm works.

## Pull requests

- One change per pull request, with tests. CI must pass, and total coverage stays at or above 80%.
- Commit messages are conventional commits: `type(scope): summary`, for example
  `fix(tracker): read a moved ticket back`.
- Keep anything specific to one organisation (its tracker, repos or rules) out of afm. It belongs in
  a pack.
- By opening a pull request you agree your contribution is licensed under the Apache License 2.0,
  the same as the rest of the project.
