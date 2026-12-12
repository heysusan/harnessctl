# Commands of harnessctl.
#   make build       builds ./harnessctl
#   make test        vets and tests the module
#   make install     vets, tests, builds, tries the built guard, then installs it as $(PREFIX)/harnessctl; the replaced
#                    one, when it differs, is kept as $(PREFIX)/.harnessctl.previous
#   make uninstall   removes $(PREFIX)/harnessctl
# Roll back from a terminal: mv -fT $(PREFIX)/.harnessctl.previous $(PREFIX)/harnessctl
PREFIX ?= $(HOME)/.local/bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

.PHONY: build test install uninstall

build:
	go build -ldflags "$(LDFLAGS)" -o harnessctl .

test:
	go vet ./... && go test ./...

# The trial runs the built file as the account guard: a Read of go.mod in the project must pass with an empty output,
# and a Read of a path of the home folder must be denied. The trap removes the temporary file on any failure.
install:
	@set -e; \
	(go vet ./... && go test ./...); \
	mkdir -p $(PREFIX); \
	t=$$(mktemp $(PREFIX)/.harnessctl.XXXXXX); \
	trap 'rm -f "$$t"' EXIT; \
	go build -ldflags "$(LDFLAGS)" -o "$$t" .; \
	r=$$(mktemp -d); \
	fail() { rm -rf "$$r"; echo 'make: the built harnessctl failed the trial run; the installed one is unchanged.' >&2; exit 1; }; \
	trial() { printf '{"tool_name":"Read","tool_input":{"file_path":"%s"},"cwd":"%s"}' "$$1" '$(CURDIR)' \
		| HARNESSCTL_REGISTRY="$$r/exceptions.jsonl" CLAUDE_PROJECT_DIR='$(CURDIR)' "$$t" hook sandbox; }; \
	out=$$(trial '$(CURDIR)/go.mod') || fail; \
	[ -z "$$out" ] || fail; \
	out=$$(trial "$$HOME/.harnessctl-trial") || fail; \
	case "$$out" in *'"permissionDecision":"deny"'*) ;; *) fail ;; esac; \
	rm -rf "$$r"; \
	printf 'harnessctl %s installed to %s\n' '$(VERSION)' '$(PREFIX)/harnessctl'; \
	if [ -e $(PREFIX)/harnessctl ] || [ -L $(PREFIX)/harnessctl ]; then cmp -s "$$t" $(PREFIX)/harnessctl || { rm -f $(PREFIX)/.harnessctl.previous && cp -P $(PREFIX)/harnessctl $(PREFIX)/.harnessctl.previous; }; fi; \
	mv -fT "$$t" $(PREFIX)/harnessctl; \
	trap - EXIT

uninstall:
	rm -f $(PREFIX)/harnessctl
