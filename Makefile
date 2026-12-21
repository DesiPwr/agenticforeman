# The same targets run locally and in CI, so a green `make lint test` here
# means a green CI run.

COVERAGE_MIN ?= 80
COVERAGE_OUT ?= coverage.out

.PHONY: all build lint test test-integration cover clean web web-check e2e

all: lint test build

build:
	go build -o bin/afm ./cmd/afm

# The web UI needs Node to build, never to run: make web writes static files
# into internal/webui/dist, which the next make build embeds. A binary built
# without it serves the API alone. The old build is cleared first, keeping
# the .gitkeep that lets Go compile with no build there.
WEB_DIST = internal/webui/dist

web:
	cd web && npm ci
	find $(WEB_DIST) -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf {} +
	cd web && npm run build

# The web app's lint, type check and tests, as CI runs them.
web-check:
	cd web && npm ci
	cd web && npm run lint
	cd web && npm run typecheck
	cd web && npm test

# The end-to-end UI suite: a real afm serve, built with the UI, on a throwaway
# store and port, with fake claude and gh and a file tracker, driven in
# headless Chromium by Playwright (web/e2e). It is not part of pull request CI;
# run it before tagging a release (docs/release.md). Failed flows are listed at
# the end with their screenshots, under web/e2e/test-results.
# E2E_INSTALL_FLAGS=--with-deps also installs Chromium's system libraries, as
# the e2e workflow does on Ubuntu.
E2E_INSTALL_FLAGS ?=

e2e: web build
	cd web/e2e && if [ -f package-lock.json ]; then npm ci; else npm install --no-audit --no-fund; fi
	cd web/e2e && npx playwright install $(E2E_INSTALL_FLAGS) chromium
	cd web/e2e && npx playwright test

# Each checkout keeps its own lint cache. A shared cache serves results from
# other afm worktrees with their paths; once one is deleted, golangci-lint
# cannot read the file back to apply its nolint comments.
GOLANGCI_LINT_CACHE ?= $(CURDIR)/.cache/golangci-lint

lint:
	GOLANGCI_LINT_CACHE=$(GOLANGCI_LINT_CACHE) golangci-lint run ./...

# Race tests with atomic coverage (internal/app takes about 10 minutes under -race in CI,
# Go's default per-package limit, so the limit is 20 minutes), then fail if total coverage is under
# COVERAGE_MIN percent.
test:
	go test -race -timeout 20m -covermode=atomic -coverprofile=$(COVERAGE_OUT) ./...
	@total=$$(go tool cover -func=$(COVERAGE_OUT) | awk '/^total:/ {sub("%", "", $$NF); print $$NF}'); \
	if [ -z "$$total" ]; then echo "coverage: no total found in $(COVERAGE_OUT)"; exit 1; fi; \
	echo "coverage: $$total% (minimum $(COVERAGE_MIN)%)"; \
	awk -v t="$$total" -v m="$(COVERAGE_MIN)" 'BEGIN { exit !(t >= m) }' || { echo "coverage: below minimum"; exit 1; }

# Integration tests talk to real services (a real Linear team) and need their
# keys in the environment, e.g. LINEAR_API_KEY. A test whose key is missing
# reports "not run" and skips.
test-integration:
	go test -race -count=1 -tags integration ./...

# The whole-epic flow (internal/epicflow): the real server takes a two-repo
# epic from its requirements document to every pull request merged, on real
# SQLite and git repos, with fake Claude, GitHub and tracker. CI runs it on
# pull requests and every push to main, so a change that breaks it is caught
# before merge and afm self-update refuses a release it fails on. It builds
# only with the epic tag, so make test leaves it out.
.PHONY: test-epic
test-epic:
	go test -race -count=1 -timeout 5m -tags epic ./internal/epicflow/

# Writes the coverage report to coverage.html rather than opening a browser, so
# agents that run it do not open tabs on the operator's screen.
cover: test
	go tool cover -html=$(COVERAGE_OUT) -o coverage.html
	@echo "coverage report: coverage.html"

clean:
	rm -rf bin $(COVERAGE_OUT)
	find $(WEB_DIST) -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf {} +
