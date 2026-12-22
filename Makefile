# copier Makefile. `make` or `make help` lists the targets.

SHELL := bash
.SHELLFLAGS := -euo pipefail -c
.DELETE_ON_ERROR:
.DEFAULT_GOAL := help
.SUFFIXES:
MAKEFLAGS += --warn-undefined-variables --no-builtin-rules --no-print-directory

# Every build and test runs at low CPU and IO priority, so the desktop stays usable while
# worktrees build. LOWPRIO=0 turns it off. demo turns it off: vhs drops frames at low priority.
LOWPRIO ?= $(if $(filter demo,$(MAKECMDGOALS)),0,1)
ifeq ($(LOWPRIO),1)
$(shell renice -n 19 -p $$PPID >/dev/null 2>&1; ionice -c 3 -p $$PPID >/dev/null 2>&1)
endif
# Use the dev shell when not in it already.
IN_NIX_SHELL ?=
ifeq ($(IN_NIX_SHELL),)
DEV ?= nix develop -c
else
DEV ?=
endif

PREFIX ?= $(HOME)/.local
ARGS ?=
NIX_FILES = git ls-files -z '*.nix'
# Tests must never reach the clipboard of the desktop they run on.
NO_DESKTOP = env -u DISPLAY -u WAYLAND_DISPLAY

# `make <verb> <noun>`, for example `make check full`: names have no - or _. A verb runs the target
# <verb>/<noun>; the noun alone does nothing.
NOUNS = format full nix actions go cli wayland x11 python
NOUN := $(firstword $(filter $(NOUNS),$(MAKECMDGOALS)))
.PHONY: $(NOUNS)
$(NOUNS): ; @:
%/: ; @echo "usage: make $* <noun>; make help lists them"; exit 2

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*?## "; printf "Usage: make <verb> [<noun>] [VAR=value]\n"} \
	  /^##@/ {printf "\n\033[1m%s\033[0m\n", substr($$0, 5)} \
	  /^[a-z0-9\/]+:.*?## / {sub("/", " ", $$1); printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

##@ Build
.PHONY: build install run clean
build: ## Build ./copier
	$(DEV) env CGO_ENABLED=0 go build -trimpath -o copier .

install: build ## Install to $(PREFIX)/bin (default ~/.local/bin)
	install -Dm755 copier $(PREFIX)/bin/copier

run: ## Run copier with ARGS
	$(DEV) go run . $(ARGS)

clean: ## Remove build output
	rm -rf copier result result-*

##@ Quality
.PHONY: fmt check/format typos lint lint/go lint/python lint/nix lint/actions
fmt: ## Format Go and Nix files
	$(DEV) golangci-lint fmt
	$(NIX_FILES) | xargs -0r $(DEV) nixfmt

check/format: ## Fail if a Go or Nix file needs formatting
	$(DEV) golangci-lint fmt --diff
	$(NIX_FILES) | xargs -0r $(DEV) nixfmt --check

typos: ## Spelling
	$(DEV) typos

ifeq ($(NOUN),)
lint: lint/go lint/python lint/nix lint/actions ## All linters
else
lint: lint/$(NOUN)
endif

lint/go: ## golangci-lint
	$(DEV) golangci-lint run ./...

lint/python: ## ruff
	$(DEV) ruff check --no-cache .

lint/nix: ## statix (anti-patterns) and deadnix (unused code)
	$(DEV) statix check .
	$(DEV) deadnix --fail .

lint/actions: ## actionlint (syntax) and zizmor (security) on the workflows
	$(DEV) actionlint
	$(DEV) zizmor --offline --quiet .github/workflows

##@ Tests
.PHONY: test test/go test/cli test/wayland test/x11
ifeq ($(NOUN),)
test: test/go test/cli test/wayland ## Fast tests
else
test: test/$(NOUN)
endif

test/go: ## Relay, sync and transfer tests with the race detector
	$(DEV) $(NO_DESKTOP) go test -race -timeout 90s ./...

test/cli: ## The real binary, relay and FUSE mounts, end to end
	$(DEV) $(NO_DESKTOP) python3 -m unittest discover -s tests -p 'test_cli.py'

test/wayland: ## The clipboard helper against a fake compositor
	$(DEV) $(NO_DESKTOP) python3 -m unittest discover -s tests -p 'test_wayland_protocol.py'

test/x11: ## The clipboard helper with GTK in a virtual X11 display
	nix develop .#x11 -c $(NO_DESKTOP) COPIER_NATIVE_TEST=1 xvfb-run -a go test -run TestNativeX11 -count=1 .

##@ Demo
.PHONY: demo
SHALE ?= shale
demo: build ## Record the README pictures (SHALE=path to the shale compositor)
	export PATH="$(CURDIR):$$PATH" FONTCONFIG_FILE="$(CURDIR)/docs/demo/fonts.conf" SHALE="$(SHALE)"; \
	  nix shell --inputs-from . nixpkgs#{vhs,tmux,file,imagemagick,foot,wtype,grim,wl-clipboard,wf-recorder,swayimg,ffmpeg} \
	  -c bash -c 'vhs docs/demo/agents.tape & bash docs/demo/desktops.sh; wait $$!'

##@ Audit
.PHONY: audit
audit: ## Known vulnerabilities (govulncheck)
	$(DEV) govulncheck ./...

##@ Aggregate
.PHONY: quick check check/full check/nix fix
# quick runs first: it fails before any compile.
quick: check/format typos ## No-compile checks

# `make check <noun>` runs one part of the gate.
ifeq ($(NOUN),)
check: ## Merge gate: quick, then everything else in parallel
	$(MAKE) quick
	$(MAKE) -j4 --output-sync=target lint/go lint/python lint/nix lint/actions test/go test/cli test/wayland build
else
check: check/$(NOUN)
endif

# A sub-make runs the gate: a `check` prerequisite would loop back to check/full.
check/full: ## check plus the X11, vulnerability and package checks
	$(MAKE) check
	$(MAKE) -j3 --output-sync=target test/x11 audit check/nix

check/nix: ## Build the Nix package and run its tests
	nix flake check -L

fix: ## Apply every automatic fix
	$(DEV) golangci-lint run --fix ./...
	$(DEV) golangci-lint fmt
	$(DEV) ruff check --no-cache --fix .
	$(DEV) statix fix .
	$(DEV) deadnix --edit .
	$(NIX_FILES) | xargs -0r $(DEV) nixfmt
	$(DEV) typos --write-changes
	$(DEV) go mod tidy
	@echo "Review the changes with 'git diff' before you commit."
