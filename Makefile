# Command-line assignments propagate through MAKEFLAGS. Accept secrets only
# from the environment, and preserve the difference between unset and empty.
ifneq ($(filter command,$(origin TWELVEDATA_API_KEY) $(origin TWELVEDATA_API_KEY_FILE)),)
$(error Supply Twelve Data credentials through the environment only)
endif
ifneq ($(origin TWELVEDATA_API_KEY),undefined)
run check-live-levels: export TWELVEDATA_API_KEY := $(value TWELVEDATA_API_KEY)
endif
ifneq ($(origin TWELVEDATA_API_KEY_FILE),undefined)
check-live-levels: export TWELVEDATA_API_KEY_FILE := $(value TWELVEDATA_API_KEY_FILE)
endif

# Check origin first. GNU Make 3.81 defines missing variables on unexport.
unexport TWELVEDATA_API_KEY TWELVEDATA_API_KEY_FILE

# Target exports also reach prerequisites on GNU Make 3.81. Keep these two
# targets prerequisite-free and clear credentials before invoking build tools.
clear_credentials = unset TWELVEDATA_API_KEY TWELVEDATA_API_KEY_FILE

EVAL_DIR ?= ../../twelvedata/hackathon-backend/evals
export EVAL_DIR BASE_URL STATE_DIR

POSTGRES_PORT ?= 55432
export POSTGRES_PORT
LOCAL_DATABASE_URL = postgres://engine:engine@127.0.0.1:$(POSTGRES_PORT)/engine?sslmode=disable

GENERATED_API := app/engine/controller/api/api.gen.go
generate_api = go tool oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml
CHART := helm/twelvedata-hackathon

# Include the service as soon as its module exists.
GO_MODULES := tools/contractcheck $(dir $(wildcard go.mod))

.PHONY: help check check-local check-levels check-mod check-contract check-fmt check-generated test integration-test lint
.PHONY: build run db-up db-down db-status generate check-all check-full eval eval-restart
.PHONY: web-ci web-build web-test
.PHONY: image helm-lint helm-template check-helm

help:
	@echo 'make db-up          Start local PostgreSQL and wait for readiness'
	@echo 'make db-status      Show local PostgreSQL status'
	@echo 'make db-down        Stop local PostgreSQL and keep its data'
	@echo 'make run            Run the engine using HTTP_ADDR and DATABASE_URL'
	@echo 'make build          Build bin/engine'
	@echo 'make web-ci         Install locked UI dependencies with npm ci (Node 24)'
	@echo 'make web-build      Build the embedded UI'
	@echo 'make web-test       Run the UI tests'
	@echo 'make image          Build twelvedata-hackathon:local for linux/amd64'
	@echo 'make helm-lint      Lint the Helm chart in strict mode'
	@echo 'make helm-template  Print local manifests for twelvedata-hackathon in example'
	@echo 'make generate       Regenerate the Go API bindings'
	@echo 'make integration-test Run Go tests against isolated PostgreSQL (TEST_DATABASE_URL)'
	@echo
	@echo 'make check          Build and test the UI, run Go, contract and Helm checks'
	@echo 'make check-helm     Lint and test rendered manifests offline (Helm, yq v4, Python 3)'
	@echo 'make check-local    Run check, PostgreSQL tests and binary restart smoke after db-up'
	@echo 'make check-levels   Run check-local, then L1-L3 and F01-F03 with the organizer runner on local market fakes'
	@echo 'make check-live-levels  Local engine, live Twelve Data (key via environment or file, optional LIVE_ONLY=daily, fundamentals or stream)'
	@echo 'make check-mod      Verify dependencies and require tidy Go module files'
	@echo 'make check-contract Validate OpenAPI and organizer fixtures (override EVAL_DIR)'
	@echo 'make check-fmt      Require clean gofmt output'
	@echo 'make check-generated Verify the generated Go API bindings'
	@echo 'make test           Run Go tests with the race detector'
	@echo 'make lint           Run golangci-lint with default settings'
	@echo
	@echo 'Live checks create real rules. Use a test engine and a fresh directory.'
	@echo '  export BASE_URL=https://engine.example STATE_DIR="$$(mktemp -d)"'
	@echo 'make check-full     Run check-all, prompt for a manual restart, then eval-restart'
	@echo 'make check-all      Run check followed by eval'
	@echo 'make eval           Run the public suite and save stream state'
	@echo 'make eval-restart   Check the same engine immediately after a manual restart'

check: web-build web-test check-mod check-contract check-fmt test lint check-helm
ifneq ($(wildcard go.mod),)
check: check-generated
check-mod check-fmt test lint: $(GENERATED_API)
endif

build: web-build
build integration-test: $(GENERATED_API)

# Finish writing embedded files before parallel Go checks read them.
ifneq ($(filter check check-all check-full build web-build,$(MAKECMDGOALS)),)
check-mod check-fmt test lint: | web-build
endif

web-ci:
	cd web && npm ci --include=dev --ignore-scripts --no-audit --no-fund --prefer-offline

web-build: web-ci
	@set -e; cd web; trap 'touch dist/.gitkeep' EXIT; \
		npm run build; test -s dist/index.html

web-test: web-ci
	cd web && npm test

# Restrict the combined check to loopback before any package opens a pool.
define validate_local
import os, re, sys
pattern = r"postgres(?:ql)?://[^/?#@]+@127\.0\.0\.1:[0-9]+/[\w-]+(?:\?sslmode=disable)?"
if not re.fullmatch(pattern, os.environ["TEST_DATABASE_URL"]):
    sys.exit("check-local requires a PostgreSQL URL with user, 127.0.0.1, port and database (optional ?sslmode=disable)")
endef

check-local: export TEST_DATABASE_URL ?= $(LOCAL_DATABASE_URL)
check-local: export guard = $(validate_local)
check-local: build
	@python3 -c "$$guard"
	@$(MAKE) check
	@$(MAKE) integration-test ENGINE_SMOKE=1 ENGINE_LEVELS=

# Opt-in: about three minutes with the organizer's unchanged waits and a SIGKILL restart.
check-levels: export TEST_DATABASE_URL ?= $(LOCAL_DATABASE_URL)
check-levels: export guard = $(validate_local)
check-levels: export CGO_ENABLED = 1
check-levels: check-local
	@python3 -c "$$guard"
	ENGINE_LEVELS=1 go test -race -v -count=1 -timeout 20m -run '^TestLevels$$' .

# Pass credentials only to the test harness and its engine, never to the build or Python.
.PHONY: check-live-levels
check-live-levels: export TEST_DATABASE_URL ?= $(LOCAL_DATABASE_URL)
check-live-levels: export guard = $(validate_local)
check-live-levels: export LIVE_ONLY ?= validation,crud,daily,fundamentals,stream
check-live-levels: export CGO_ENABLED = 1
check-live-levels:
	@$(clear_credentials); python3 -c "$$guard"
	@$(clear_credentials); $(MAKE) build
	@set -e; tmp=$$($(clear_credentials); mktemp -d); \
	trap '$(clear_credentials); rm -f "$$tmp/live.test"; rmdir "$$tmp"' EXIT; \
	($(clear_credentials); go test -race -c -o "$$tmp/live.test" .); \
	"$$tmp/live.test" -test.v -test.timeout=20m -test.run '^TestLiveLevels$$' -live-levels

db-up:
	docker compose up --detach --wait --wait-timeout 60 postgres

db-down:
	docker compose down

db-status:
	docker compose ps --all postgres

run: export DATABASE_URL ?= $(LOCAL_DATABASE_URL)
run: export HTTP_ADDR ?= 127.0.0.1:18080
run:
	@$(clear_credentials); $(MAKE) $(GENERATED_API) web-build
	@set -e; tmp=$$($(clear_credentials); mktemp -d); \
	trap '$(clear_credentials); rm -f "$$tmp/engine"; rmdir "$$tmp"' EXIT; \
	($(clear_credentials); go build -o "$$tmp/engine" .); \
	"$$tmp/engine" serve

build:
	mkdir -p bin
	go build -o bin/engine .

image:
	docker build --platform linux/amd64 -t twelvedata-hackathon:local .

helm-lint:
	helm lint --strict $(CHART)

helm-template:
	@helm template twelvedata-hackathon $(CHART) --namespace example

check-helm: helm-lint
	@python3 tools/helmcheck/check.py $(CHART)

# Use one file target so parallel goals share generation. An explicit generate refreshes it.
.PHONY: force-generate
force-generate:

generate check-generated: $(GENERATED_API)

$(GENERATED_API): api/openapi.yaml api/oapi-codegen.yaml go.mod go.sum Makefile $(if $(filter generate,$(MAKECMDGOALS)),force-generate)
	@set -e; mkdir -p "$(@D)"; \
	tmp=$$(mktemp "$@.tmp.XXXXXX"); trap 'rm -f "$$tmp"' EXIT; \
	$(generate_api) > "$$tmp"; chmod 644 "$$tmp"; mv "$$tmp" "$@"

check-generated:
	@set -e; tmp=$$(mktemp); trap 'rm -f "$$tmp"' EXIT; \
	$(generate_api) > "$$tmp"; diff -u "$(GENERATED_API)" "$$tmp" || \
	{ echo 'Go API bindings are out of date. Run make generate.' >&2; exit 1; }

check-mod:
	@set -e; for dir in $(GO_MODULES); do (cd "$$dir" && go mod verify && go mod tidy -diff); done

check-contract:
	@set -e; root=$$PWD; evals=$$(cd "$$EVAL_DIR" && pwd -P); \
	cd tools/contractcheck && go run -mod=readonly . "$$root/api/openapi.yaml" "$$evals"

check-fmt:
	@files=$$(gofmt -l .) || exit 1; \
	if [ -n "$$files" ]; then printf '%s\n' "$$files"; exit 1; fi

test lint integration-test: export CGO_ENABLED = 1
test:
	@set -e; for dir in $(GO_MODULES); do (cd "$$dir" && TEST_DATABASE_URL= ENGINE_SMOKE= ENGINE_LEVELS= go test -race ./...); done

integration-test: export TEST_DATABASE_URL ?=
integration-test:
	@test -n "$$TEST_DATABASE_URL" || { echo 'Set TEST_DATABASE_URL to an isolated PostgreSQL database or schema.' >&2; exit 1; }
	go test -race -count=1 ./...

lint:
	@set -e; for dir in $(GO_MODULES); do (cd "$$dir" && golangci-lint run ./...); done

# Keep live operations sequential even with make -j.
check-all: check
	@$(MAKE) eval

check-full: check-all
	@echo 'SIGKILL only the test engine and relaunch with the same storage and URL.'; \
	printf 'Type restarted to continue: '; read -r answer && [ "$$answer" = restarted ]
	@$(MAKE) eval-restart

# The runner overwrites its output and does not record the server URL.
define validate_live
import os, re, sys
from pathlib import Path
base = os.environ["BASE_URL"]
if not re.fullmatch(r"https?://[^@/?#\s]+(?:/[^?#\s]*)?", base):
    sys.exit("Set BASE_URL to an HTTP(S) test engine without credentials, query or fragment")
state = Path(os.environ["STATE_DIR"])
if not state.is_absolute() or not state.is_dir() or state.is_symlink():
    sys.exit("Set STATE_DIR to an absolute directory from mktemp -d")
state = state.resolve()
evals = Path(os.environ["EVAL_DIR"]).resolve()
if not (evals / "run_evals.py").is_file() or not (evals / "public_cases.json").is_file():
    sys.exit("Set EVAL_DIR to the organizer evals directory")
for root in (Path.cwd(), evals.parent):
    if root == state or root in state.parents:
        sys.exit("Keep STATE_DIR outside both checkouts")
server, saved = state / "base-url", state / "state.json"
if sys.argv[1] == "eval":
    if any(state.iterdir()):
        sys.exit("Use an empty STATE_DIR for each new run")
    with (state / "base-url.pending").open("x") as f:
        f.write(base)
else:
    if server.is_symlink() or not server.is_file() or server.read_text() != base:
        sys.exit("Use the original BASE_URL and STATE_DIR")
    if saved.is_symlink() or not saved.is_file() or not saved.stat().st_size:
        sys.exit("No saved stream state in STATE_DIR")
endef

eval eval-restart: export guard = $(validate_live)
runner = python3 "$$EVAL_DIR/run_evals.py" --cases "$$EVAL_DIR/public_cases.json" --url "$$BASE_URL"

# A failed public run can still leave state.json. Only publish the URL on success.
eval:
	@python3 -c "$$guard" "$@"
	@$(runner) --save-state "$$STATE_DIR/state.json"
	@test -s "$$STATE_DIR/state.json" || { echo 'Runner did not save stream state'; exit 1; }
	@mv "$$STATE_DIR/base-url.pending" "$$STATE_DIR/base-url"

eval-restart:
	@python3 -c "$$guard" "$@"
	@$(runner) --after-restart "$$STATE_DIR/state.json"
