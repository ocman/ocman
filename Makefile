.PHONY: adr-check docs docs-build dev dev-backend dev-remote dev-relay dev-frontend dev-prod dev-prod-watch kill-dev restart-claude-supervisors frontend-deps build build-frontend build-backend build-desktop install-plugin installer-mac run clean test test-dev-scripts test-all-fast test-backend test-frontend test-e2e test-e2e-dev perf install-e2e-browsers test-race test-fuzz coverage coverage-check coverage-local lint lint-backend lint-frontend lint-css-tokens lint-fuzz-scripts lint-release-scripts lint-ci-scripts contracts proto otel-up otel-down otel-logs otel-reset check-caddy-host caddy-up caddy-down caddy-cert install-hooks help

# Build version, stamped into main.version (CLI + desktop) and the macOS
# bundle's Info.plist. Override: make build VERSION=1.2.3
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# --- OTel dev defaults ----------------------------------------------------
#
# Dev targets export the local LGTM stack as the default OTLP endpoint so
# `make dev` / `dev-prod*` / `dev-backend` automatically ship traces and
# metrics to it (assuming `make otel-up` is running). The variable is set
# via `?=` so an operator can override per-invocation:
#
#   make dev OTEL_EXPORTER_OTLP_ENDPOINT=                       # disable
#   make dev OTEL_EXPORTER_OTLP_ENDPOINT=http://other:4318      # remote
#
# Empty value disables telemetry (telemetry.Init treats unset/empty as
# no-op). Using OTLP/HTTP because it's simpler and the LGTM image
# accepts both.
export OTEL_EXPORTER_OTLP_ENDPOINT ?= http://localhost:4318
export OTEL_SERVICE_NAME ?= ocman-dev

# --- Share relay dev default ----------------------------------------------
#
# Dev targets point ocman at the local relay from `make dev-relay`, the same
# way the OTel endpoint above is wired up: it costs nothing when the relay
# is not running, and Settings → Sharing then shows the value so you can
# confirm it took effect. Override per-invocation:
#
#   make dev OCMAN_RELAY_URL=                          # no relay (local-only shares)
#   make dev OCMAN_RELAY_URL=https://share.example.com # a deployed relay
export OCMAN_RELAY_URL ?= http://localhost:$(RELAY_PORT)

# --- Development databases ------------------------------------------------
# The main checkout is the daily driver and keeps the real application state
# and conversation history (state.db and state_conv.db in ~/.local/share/ocman).
# Linked worktrees and non-Git copies keep both checkout-local: state in .dev/,
# whose directory also holds provider runtime state and artifacts, and history
# outside Air's disposable build directory, at its established path so existing
# development history is not orphaned.
DEV_TARGETS := dev dev-prod dev-prod-watch dev-backend dev-remote
# An empty prefix means this directory is the checkout root, not a non-Git copy
# nested inside another checkout.
DEV_MAIN_CHECKOUT := $(shell p=$$(git -C '$(CURDIR)' rev-parse --show-prefix 2>/dev/null) && [ -z "$$p" ] && d=$$(git -C '$(CURDIR)' rev-parse --absolute-git-dir 2>/dev/null) && c=$$(git -C '$(CURDIR)' rev-parse --path-format=absolute --git-common-dir 2>/dev/null) && [ "$$d" = "$$c" ] && echo 1)
$(DEV_TARGETS): export OCMAN_STATE_DB ?= $(if $(DEV_MAIN_CHECKOUT),,$(CURDIR)/.dev/state.db)
$(DEV_TARGETS): export OCMAN_CONVERSATIONS_DB ?= $(if $(OCMAN_STATEV2_DB),$(OCMAN_STATEV2_DB),$(if $(DEV_MAIN_CHECKOUT),,$(CURDIR)/state_conv.db))

# --- dev targets ----------------------------------------------------------
dev dev-prod dev-prod-watch dev-remote dev-frontend: frontend-deps

frontend-deps:
	cd frontend && pnpm install --frozen-lockfile

# The dev loop lives in scripts/dev.sh, not here. `make` catches Ctrl+C and
# does not forward it to a recipe shell, so a Makefile-hosted dev loop leaves
# air/vite orphaned on Ctrl+C (worst inside tmux). `exec`ing the script makes
# IT the foreground process, so Ctrl+C reaches it and its trap reaps cleanly.

# Run both backend (air) and frontend (vite) with live reload
dev: kill-dev
	@echo "Starting ocman dev environment (backend :8229, frontend :8228)..."
	@exec ./scripts/dev.sh dev

# Run with production frontend build + backend live reload (manual frontend rebuild)
dev-prod:
	@echo "Starting ocman PRODUCTION MODE (manual frontend rebuild)..."
	@cd frontend && pnpm build
	@exec ./scripts/dev.sh prod

# Run with production frontend build + auto-rebuild on changes + backend live reload
dev-prod-watch:
	@echo "Starting ocman PRODUCTION MODE with auto-rebuild..."
	@exec ./scripts/dev.sh prod-watch

dev-backend:
	@mkdir -p tmp
	@air 2>&1 | tee tmp/air.log

# Run backend only with the remote-access gRPC server enabled
# (multi-remote support). scripts/dev.sh overrides .air.toml's full_bin
# to add -remote-listen 0.0.0.0:8230 to the backend flags.
dev-remote: kill-dev
	@mkdir -p tmp
	@echo "Starting ocman dev environment WITH REMOTE ACCESS..."
	@echo "  Backend (air):    http://localhost:8229"
	@echo "  Remote  (gRPC):   localhost:8230"
	@echo "  Backend log:      tmp/air.log"
	@echo ""
	@exec ./scripts/dev.sh remote

dev-frontend:
	@mkdir -p tmp
	@cd frontend && pnpm dev 2>&1 | tee ../tmp/vite-dev.log

# Run the share relay locally (cmd/ocman-relay) on :8231.
#
# Storage lives under tmp/ so `make clean` and .gitignore already cover it —
# a relay store is disposable ciphertext, nothing worth keeping between runs.
# Override any of these to test other configurations, e.g.
#   make dev-relay RELAY_TTL=1m           # exercise expiry sweeps
#   make dev-relay RELAY_STORE=/tmp/other # a store that survives make clean
RELAY_PORT  ?= 8231
RELAY_ADDR  ?= 0.0.0.0:$(RELAY_PORT)
RELAY_STORE ?= tmp/relay-data
RELAY_TTL   ?= 720h

dev-relay: ## Run the share relay locally (:8231, store in tmp/relay-data)
	@mkdir -p tmp
	@echo "Starting ocman share relay..."
	@echo "  Bind:             $(RELAY_ADDR)"
	@echo "  API:              http://localhost:$(RELAY_PORT)/s"
	@echo "  Health:           http://localhost:$(RELAY_PORT)/healthz"
	@echo "  Store:            $(RELAY_STORE)"
	@echo "  TTL:              $(RELAY_TTL)"
	@if [ ! -f internal/webui/static/index.html ]; then \
		echo ""; \
		echo "  NOTE: no frontend build found, so the /v/<id> viewer will 404."; \
		echo "        Run 'cd frontend && pnpm build' to embed it."; \
	fi
	@echo ""
	@exec go run ./cmd/ocman-relay \
		-addr $(RELAY_ADDR) \
		-store $(RELAY_STORE) \
		-ttl $(RELAY_TTL)

restart-claude-supervisors: ## Stop managed Claude supervisors; next create/send relaunches them (interrupts active turns)
	@command -v tmux >/dev/null
	@for server in ocman-agents ocman-provider; do \
		tmux -L "$$server" list-sessions -F '#{session_name}' 2>/dev/null | \
		while IFS= read -r session; do \
			case "$$session" in \
				claudecode-*) \
					tmux -L "$$server" kill-session -t "=$$session" || exit $$?; \
					echo "Stopped $$session on $$server; next create/send will relaunch it." ;; \
			esac; \
		done || exit $$?; \
	done

# Emergency nuke: stop this checkout's leftover dev runs (including frontend
# watchers, which hold no port), then kill anything holding the dev ports. Use
# when a previous `make dev*` died badly and left orphans squatting on 8228 /
# 8229. Safe to run even when nothing is listening — xargs is a no-op on empty
# stdin on both BSD and GNU.
kill-dev:
	@./scripts/dev-reap.sh
	@echo "Reclaiming dev ports 8228, 8229, 8230, and $(RELAY_PORT)..."
	@for port in 8228 8229 8230 $(RELAY_PORT); do \
		lsof -tiTCP:$$port -sTCP:LISTEN 2>/dev/null | xargs kill -9 2>/dev/null || true; \
	done
	@pkill -x air 2>/dev/null || true
	@echo "Done. Run 'make dev' / 'make dev-remote' / 'make dev-prod-watch' to restart."

# Marketing/docs site (Hugo, sources in site/, content mounted from docs/)
# Reachable from other machines by default; override DOCS_HOST so generated
# links point at the address you browse from, e.g.
#   make docs DOCS_HOST=192.168.1.20
DOCS_BIND ?= 0.0.0.0
DOCS_HOST ?= localhost
DOCS_PORT ?= 1313
docs: ## Serve the docs site with live reload and open it (DOCS_BIND/DOCS_HOST/DOCS_PORT)
	cd site && hugo server --bind $(DOCS_BIND) --port $(DOCS_PORT) \
		--baseURL http://$(DOCS_HOST) --openBrowser --navigateToChanged

docs-build: ## Build the static docs site into site/public
	cd site && hugo --minify --gc --cleanDestinationDir
	test ! -e site/public/docs/adr
	test ! -e site/public/docs/agents

# Production build
build: build-frontend build-backend

build-frontend: frontend-deps
	cd frontend && pnpm build

build-backend:
	go build -ldflags "-X main.version=$(VERSION)" -o ocman .

# Bundled plugins are trusted native code built from this checkout; nothing is
# downloaded. -trimpath keeps the checksum ocman approves reproducible.
PLUGIN ?= slack
PLUGIN_DIR ?= $(HOME)/.local/share/ocman/plugins
# The fixture lives in the nested SDK module, so it is built by import path.
PLUGIN_PKG = $(if $(filter fixture,$(PLUGIN)),github.com/ocman/ocman/sdk/examples,./examples)/ocman-plugin-$(PLUGIN)

install-plugin: ## Build a bundled plugin into PLUGIN_DIR (PLUGIN=slack|beads|workspaces|fixture|catalog)
	@mkdir -p "$(PLUGIN_DIR)"
	@if [ -f examples/ocman-plugin-$(PLUGIN)/ui/package.json ]; then \
		pnpm --dir examples/ocman-plugin-$(PLUGIN)/ui install --frozen-lockfile && \
		pnpm --dir examples/ocman-plugin-$(PLUGIN)/ui build; \
	fi
	go build -trimpath -o "$(PLUGIN_DIR)/ocman-plugin-$(PLUGIN)" $(PLUGIN_PKG)
	@shasum -a 256 "$(PLUGIN_DIR)/ocman-plugin-$(PLUGIN)" 2>/dev/null || sha256sum "$(PLUGIN_DIR)/ocman-plugin-$(PLUGIN)"
	@echo "Rescan in Settings -> Plugins on this machine, then configure and enable it."

# Desktop (Wails) build — produces a native .app / binary via `wails build`.
#
# Asset architecture: the desktop binary boots the same Go HTTP server used
# in CLI mode and proxies the Wails WebView to it (see internal/gui/app.go).
# All assets are therefore served from the Go `//go:embed static/*` FS in
# internal/webui/static — NOT from Wails's own asset server. So the frontend
# must be built into internal/webui/static (the `pnpm build` output).
# The window links Wails only with the gui tag; headless builds leave it out.
build-desktop: build-frontend ## Build the Wails desktop app (outputs to build/bin/)
	@mkdir -p build
	rsvg-convert -w 1024 -h 1024 frontend/public/favicon.svg -o build/appicon.png
	wails build -tags gui -skipbindings -s -o ocman-desktop -ldflags "-X main.version=$(VERSION)"
	@# wails.json's productVersion is static; stamp the real version into the bundle.
	@if [ -f build/bin/ocman.app/Contents/Info.plist ]; then \
		plutil -replace CFBundleShortVersionString -string "$(VERSION)" build/bin/ocman.app/Contents/Info.plist && \
		plutil -replace CFBundleVersion -string "$(VERSION)" build/bin/ocman.app/Contents/Info.plist; \
	fi
	@# Flush the macOS icon/LaunchServices cache so the Dock shows the
	@# updated icon immediately without a logout. No-op on non-macOS.
	@if [ "$$(uname)" = "Darwin" ]; then \
		/System/Library/Frameworks/CoreServices.framework/Versions/A/Frameworks/LaunchServices.framework/Versions/A/Support/lsregister \
			-f build/bin/ocman.app 2>/dev/null || true; \
		killall Dock 2>/dev/null || true; \
	fi

# ---- macOS DMG installer --------------------------------------------------
#
# Requires: brew install create-dmg
#
# Produces dist/ocman.dmg — a drag-to-Applications installer with:
#   • Custom background colour (matches the app's dark UI)
#   • Icon position tuned for a single-app window
#   • Symlink to /Applications so the user just drags the .app
#
# Usage:
#   make installer-mac              # build .app then wrap in .dmg
#   make installer-mac BUILD=0      # skip the wails build (already done)
#   make installer-mac CI=1         # skip the Finder-prettifying AppleScript
#                                   #   (auto-set when $CI is non-empty; required
#                                   #    for headless runners — Forgejo Actions,
#                                   #    GitHub Actions, `act`, etc. — where
#                                   #    Finder times out with AppleEvent -1712)
#
BUILD ?= 1
# Auto-detect CI environments. GitHub Actions / Forgejo / GitLab / CircleCI all
# export $CI=true. `act` also exports $CI. Locally CI is empty, so the DMG keeps
# its pretty Finder layout.
CREATE_DMG_CI_FLAGS := $(if $(CI),--skip-jenkins,)

installer-mac: ## Build macOS DMG installer (requires create-dmg)
	@command -v create-dmg >/dev/null 2>&1 || { \
		echo "create-dmg not found. Install with:  brew install create-dmg"; exit 1; }
	@if [ "$(BUILD)" = "1" ]; then $(MAKE) build-desktop; fi
	@mkdir -p dist
	@rm -f dist/ocman.dmg
	@# Use the app icon if present (build-desktop produces build/appicon.png).
	@# Checked at run time by the shell so BUILD=1 sees a freshly built icon.
	@create-dmg \
		$(CREATE_DMG_CI_FLAGS) \
		--volname "ocman" \
		$$([ -f build/appicon.png ] && echo --volicon build/appicon.png) \
		--window-pos 200 120 \
		--window-size 540 380 \
		--icon-size 128 \
		--icon "ocman.app" 140 190 \
		--hide-extension "ocman.app" \
		--app-drop-link 400 190 \
		--no-internet-enable \
		"dist/ocman.dmg" \
		"build/bin/"
	@echo ""
	@echo "  Installer: dist/ocman.dmg"

run: build
	./ocman -addr 127.0.0.1:8228

clean:
	rm -rf ocman tmp internal/webui/static/assets

# Run both Go and frontend test suites
test: test-backend test-frontend test-dev-scripts

test-dev-scripts: ## Test development scripts without launching ocman
	python3 scripts/dev_test.py
	python3 scripts/air_config_test.py
	python3 scripts/test_install.py
	bash scripts/lint-backend_test.sh

# Run the backend, frontend and e2e suites in parallel. Each runner stops at
# its first failing test (Go -failfast, Vitest --bail=1, Playwright
# --max-failures=1); make then waits for the other running suites and exits
# non-zero.
test-all-fast: ## Run backend, frontend, and e2e suites in parallel (fail fast)
	@$(MAKE) -j3 --no-print-directory test-backend test-frontend test-e2e \
		GO_TEST_FLAGS=-failfast VITEST_FLAGS=--bail=1 PLAYWRIGHT_FLAGS=--max-failures=1

# sdk/ is a nested module (github.com/ocman/ocman/sdk); root ./... skips it.
test-backend:
	go test $(GO_TEST_FLAGS) ./...
	cd sdk && go test $(GO_TEST_FLAGS) ./...

test-frontend:
	cd frontend && pnpm test $(VITEST_FLAGS)

# Run Playwright end-to-end tests. Build the bundle first so the Playwright
# webServer can serve `vite preview` from it; `make lint` owns typechecking.
test-e2e: ## Run Playwright end-to-end tests
	cd frontend && pnpm exec vite build && pnpm test:e2e $(PLAYWRIGHT_FLAGS)

# Run Playwright against the Vite dev server (StrictMode, HMRless test run).
# Use this when a regression reproduces only in local dev mode.
test-e2e-dev: ## Run Playwright end-to-end tests against Vite dev mode
	cd frontend && E2E_USE_DEV_SERVER=1 pnpm test:e2e

# Interaction bench: profiling build, mocked API, 4x CPU throttle (docs/other/profiling.md).
perf: ## Run the frontend interaction-latency bench
	cd frontend && pnpm perf

# Install Playwright browser binaries used by e2e tests.
install-e2e-browsers: ## Install Playwright browser binaries
	cd frontend && pnpm exec playwright install

# Run Go tests with the race detector. Frontend tests are not race-detector
# relevant so they're skipped here — run `make test` for the full suite.
test-race: ## Run Go tests with -race
	go test -race ./internal/...
	cd sdk && go test -race ./...

# Run every Fuzz* target across internal/ for FUZZTIME each. Fuzzing is
# opt-in: `go test` only runs the seed corpus unless -fuzz is passed, so the
# regular test suite stays fast. The run stops at the first failure; Go
# writes the crashing input under the package's testdata/fuzz/.
# FUZZTIME reaches the script through the environment, never the recipe's
# shell source.
FUZZTIME ?= 10s
export FUZZTIME
test-fuzz: ## Run all Fuzz* targets for FUZZTIME (default 10s) each
	./scripts/fuzz.sh

# Collect total line coverage into coverage/*.json. Pass SUITE=go or
# SUITE=frontend to collect just one side (default: both). Drives the
# CI coverage ratchet (spec/ci-coverage-ratchet).
coverage: ## Collect coverage into coverage/*.json (SUITE=go|frontend|all)
	./scripts/coverage-collect.sh $(SUITE)

# Compare the collected coverage/*.json against a baseline directory
# and fail if any suite dropped beyond the grace tolerance. CI passes
# BASELINE_DIR pointing at the gh-pages baseline; missing baseline =
# pass.
coverage-check: ## Compare coverage/*.json against $(BASELINE_DIR)
	./scripts/coverage-ratchet.sh "$(BASELINE_DIR)" $(SUITE)

# Pre-push ratchet (make install-hooks): collect one suite, fetch the
# gh-pages baseline into a temp dir and compare that suite. A missing
# baseline (first run, offline) passes. Hook-exported Git paths are unset
# so test fixtures cannot redirect into this repository.
coverage-local: ## Collect coverage and check it against gh-pages (SUITE=go|frontend|all)
	@unset $$(git rev-parse --local-env-vars); \
	baseline=$$(mktemp -d); trap 'rm -rf "$$baseline"' EXIT; \
	$(MAKE) --no-print-directory coverage SUITE=$(SUITE) && \
	./scripts/coverage-fetch-baseline.sh "$$baseline" && \
	$(MAKE) --no-print-directory coverage-check SUITE="$(filter-out all,$(SUITE))" BASELINE_DIR="$$baseline"

# Run all linters and type checks
lint: lint-backend lint-frontend lint-css-tokens lint-fuzz-scripts lint-release-scripts lint-ci-scripts

# golangci-lint's standard linter set includes govet.
# --allow-serial-runners waits, without a deadline, for a lint running in
# another checkout instead of failing after 5 seconds.
lint-backend:
	golangci-lint run --allow-serial-runners ./...
	cd sdk && go mod tidy -diff
	cd sdk && golangci-lint run --allow-serial-runners --config ../.golangci.yml ./...

lint-frontend:
	cd frontend && pnpm exec tsrs -b && pnpm lint

# Guard against var(--x) naming a custom property defined nowhere, which
# silently falls back to inherited styles (off-theme UI).
lint-css-tokens:
	./scripts/check_css_tokens_test.sh
	./scripts/check-css-tokens.sh

# Self-test for the weekly fuzz job's script, against a fake go binary: a
# run that fuzzes nothing or hits a failing target must fail.
lint-fuzz-scripts:
	./scripts/fuzz_test.sh

# Self-tests for the app and SDK release tag calculation, against throwaway repos.
lint-release-scripts:
	python3 scripts/test_goreleaser.py
	python3 scripts/test_publish_desktop_cask.py
	./scripts/release-tag_test.sh
	./scripts/sdk-next-tag_test.sh
	python3 scripts/test_tag_selection.py
	python3 scripts/test_check_published_release.py

# Self-tests for the scripts CI uses to read pinned tool versions, to list the
# Go packages coverage runs and to require design records.
lint-ci-scripts:
	./scripts/ci-tool-versions_test.sh
	./scripts/go-test-packages_test.sh
	./scripts/check-adr_test.sh
	bash -n install.sh
	python3 scripts/test_install.py

# Compares committed work with origin/main, as CI does for a PR.
adr-check: ## Check that feature commits add or update a design record
	./scripts/check-adr.sh

# Refresh the Go DTO snapshot (frontend/src/lib/contracts/go-dtos.json) that
# the frontend's hand-written API types are checked against. The Go test
# fails when the snapshot is stale; the vitest contract test fails when
# api.types.ts no longer matches it.
contracts: ## Regenerate the frontend API contract snapshot from the Go DTOs
	UPDATE_FRONTEND_CONTRACTS=1 go test -count=1 ./internal/frontendcontract/

# Regenerate the gRPC stubs for the multi-remote contract. Requires
# protoc plus the Go plugins:
#   go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
#   go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
# The generated *.pb.go are committed so CI / make build don't need protoc.
proto:
	PATH="$$(go env GOPATH)/bin:$$PATH" protoc \
		--go_out=. --go_opt=module=github.com/ocman/ocman \
		--go-grpc_out=. --go-grpc_opt=module=github.com/ocman/ocman \
		internal/remote/proto/remote.proto

# --- Local observability stack (Grafana LGTM) ----------------------------
#
# Spins up grafana/otel-lgtm: Grafana on :3000 and OTLP/HTTP on :4318
# (ocman exports OTLP/HTTP only). Pre-wired Loki/Tempo/Mimir datasources, anonymous
# Admin enabled (dev-only). See deploy/docker-compose.otel.yml.

otel-up:
	docker compose -f deploy/docker-compose.otel.yml up -d
	@echo ""
	@echo "  Grafana:    http://localhost:3000  (anonymous Admin)"
	@echo "  OTLP/HTTP:  http://localhost:4318"
	@echo ""
	@echo "  Run ocman with:  ./ocman --otel=http://localhost:4318"

otel-down:
	docker compose -f deploy/docker-compose.otel.yml down

otel-logs:
	docker compose -f deploy/docker-compose.otel.yml logs -f lgtm

# Wipe the persisted telemetry volume too. Use when stale data clutters
# Grafana or you want a clean slate after schema changes.
otel-reset:
	docker compose -f deploy/docker-compose.otel.yml down -v

# --- Local HTTPS via Caddy + Tailscale -----------------------------------
#
# Exposes ocman at https://$(OCMAN_CADDY_HOST) so that browser APIs
# requiring a secure context (service workers, Web Push) work on other
# devices connected to your tailnet.
#
# Set OCMAN_CADDY_HOST to your own Tailscale hostname (see .envrc.example):
#   export OCMAN_CADDY_HOST=$$(tailscale status --json | jq -r .Self.DNSName | sed 's/\.$$//')
#
# Caddy uses `get_certificate tailscale` — it delegates cert issuance to
# the Tailscale daemon, which gets a Let's Encrypt cert for your ts.net
# hostname. No manual CA installation needed on the client; the cert is
# already trusted by all devices on the tailnet.
#
# One-time setup:
#   1. brew install caddy
#   2. make caddy-up            # Caddy fetches the cert automatically on first start

# ponytail: one guard shared by every caddy target.
check-caddy-host:
	@test -n "$(OCMAN_CADDY_HOST)" || { \
		echo "OCMAN_CADDY_HOST is not set (e.g. my-machine.tailnet.ts.net). See .envrc.example"; exit 1; }
	@command -v tailscale >/dev/null 2>&1 || { \
		echo "tailscale not found or not running"; exit 1; }

caddy-up: check-caddy-host ## Start Caddy HTTPS proxy (OCMAN_CADDY_HOST → :8228)
	@command -v caddy >/dev/null 2>&1 || { \
		echo "caddy not found. Install with:  brew install caddy"; exit 1; }
	caddy start --config deploy/Caddyfile
	@echo ""
	@echo "  ocman is now available at:"
	@echo "  https://$(OCMAN_CADDY_HOST)"

caddy-down: ## Stop the Caddy HTTPS proxy
	caddy stop

caddy-cert: check-caddy-host ## Pre-fetch the Tailscale TLS cert (optional; caddy-up does this automatically)
	tailscale cert $(OCMAN_CADDY_HOST)

install-hooks: ## Install pre-commit + pre-push hooks (requires pre-commit: pip install pre-commit)
	pre-commit install
	pre-commit install --hook-type pre-push

# --- Help ----------------------------------------------------------------
#
# `make help` lists every target with a `## ` doc comment after the
# colon. Targets without a doc comment are intentionally hidden from
# the listing — most of them are dev-loop internals (frontend-deps,
# build-frontend, etc) that the user shouldn't need to invoke
# directly.
help: ## Show this help
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)
