EVAL_DIR ?= ../../twelvedata/hackathon-backend/evals
export EVAL_DIR BASE_URL STATE_DIR

# Include the service as soon as its module exists.
GO_MODULES := tools/contractcheck $(dir $(wildcard go.mod))

.PHONY: help check check-mod check-contract check-fmt test lint check-all check-full eval eval-restart

help:
	@echo 'make check          Run all local checks without a running engine'
	@echo 'make check-mod      Verify dependencies and require tidy Go module files'
	@echo 'make check-contract Validate OpenAPI and organizer fixtures (override EVAL_DIR)'
	@echo 'make check-fmt      Require clean gofmt output'
	@echo 'make test           Run Go tests with the race detector'
	@echo 'make lint           Run golangci-lint with default settings'
	@echo
	@echo 'Live checks create real rules. Use a test engine and a fresh directory.'
	@echo '  export BASE_URL=https://engine.example STATE_DIR="$$(mktemp -d)"'
	@echo 'make check-full     Run check-all, prompt for a manual restart, then eval-restart'
	@echo 'make check-all      Run check followed by eval'
	@echo 'make eval           Run the public suite and save stream state'
	@echo 'make eval-restart   Check the same engine immediately after a manual restart'

check: check-mod check-contract check-fmt test lint

check-mod:
	@set -e; for dir in $(GO_MODULES); do (cd "$$dir" && go mod verify && go mod tidy -diff); done

check-contract:
	@set -e; root=$$PWD; evals=$$(cd "$$EVAL_DIR" && pwd -P); \
	cd tools/contractcheck && go run -mod=readonly . "$$root/api/openapi.yaml" "$$evals"

check-fmt:
	@files=$$(gofmt -l .) || exit 1; \
	if [ -n "$$files" ]; then printf '%s\n' "$$files"; exit 1; fi

test lint: export CGO_ENABLED = 1
test:
	@set -e; for dir in $(GO_MODULES); do (cd "$$dir" && go test -race ./...); done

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
