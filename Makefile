APP        := code-pantry
PORT       := 8438
BOARD_PORT := 6438
# `git describe --dirty` only notices modifications to TRACKED files, so an
# untracked .go file would change the binary and leave the stamp claiming a
# clean commit. That is the exact lie the stamp exists to prevent, so the
# working tree is consulted too. Ignored paths (bin/, dist/) do not count.
# A promoted commit carries two tags, the rc it was and the release it became,
# and git describe may name either. The release is the true name, so a release
# tag on HEAD wins; everything else is what describe says.
GIT_RELEASE  := $(shell git tag --points-at HEAD --list 'v*' 2>/dev/null | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$$' | sort -V | tail -1)
GIT_DESCRIBE := $(or $(GIT_RELEASE),$(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null || echo dev))
GIT_UNCLEAN  := $(shell git status --porcelain 2>/dev/null | head -1)
VERSION      := $(if $(GIT_UNCLEAN),$(patsubst %-dirty,%,$(GIT_DESCRIBE))-dirty,$(GIT_DESCRIBE))
LDFLAGS    := -s -w -X main.version=$(VERSION)
GOFLAGS    := CGO_ENABLED=0

# Installation.
#
# ~/.local/bin by default so nothing here ever needs sudo. DESTDIR is honoured
# for packaging. Override either on the command line: make install PREFIX=/usr/local
PREFIX  ?= $(HOME)/.local
BINDIR  ?= $(PREFIX)/bin
DESTDIR ?=

# Where `install` stages a copy of the binary for the pantry to hold: the
# pantry's base, e.g. make install PANTRY=/srv/pantry. The tool exists to tell
# you what you have after a disaster, and it is no use if the only copy of it
# lived on the machine that died. No default: a guessed path is how a copy
# lands somewhere nobody looks, so unset means nothing is staged.
PANTRY  ?=

.PHONY: build test run release fmt vet docs clean check-cgo dev-publish dev-publish-stop \
        backlog-publish backlog-publish-stop changelog check-port \
        install uninstall install-timer uninstall-timer install-attach uninstall-attach \
        install-connected uninstall-connected stage check-stamp

build:
	$(GOFLAGS) go build -ldflags "$(LDFLAGS)" -o bin/$(APP) ./cmd/$(APP)

test:
	$(GOFLAGS) go test ./...

run: build
	./bin/$(APP) $(ARGS)

fmt:
	go fmt ./...

vet:
	$(GOFLAGS) go vet ./...

# docs/inventory.md, from the model. A test fails when it is out of date.
docs:
	WRITE_DOCS=1 $(GOFLAGS) go test -count=1 -run TestTheFieldReferenceIsUpToDate ./internal/config

# ADR-0001: the binary must be genuinely static. A cgo dependency sneaking in
# would silently produce a dynamically-linked binary that fails on a rescue ISO.
check-cgo:
	@CGO_ENABLED=0 go build -o /dev/null ./... \
	  && echo "ok: builds with CGO_ENABLED=0" \
	  || (echo "FAIL: something needs cgo — see docs/adr/0001" && exit 1)

release: check-cgo test
	@mkdir -p dist
	CGO_ENABLED=0 GOOS=linux  GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/$(APP)-linux-amd64 ./cmd/$(APP)
	CGO_ENABLED=0 GOOS=linux  GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/$(APP)-linux-arm64 ./cmd/$(APP)
	@echo "built $(VERSION)"

# ── installation ────────────────────────────────────────────────────────────
#
# The version is stamped from `git describe`, so an
# installed binary can always say what it is. A -dirty tree would produce one
# that claims a version it is not, and the whole point of the stamp is being
# able to trust it when something is wrong. FORCE=1 is the deliberate override.
check-stamp:
	@case "$(VERSION)" in \
	  *-dirty) \
	    if [ "$(FORCE)" = "1" ]; then \
	      echo "warning: installing $(VERSION) — uncommitted changes, FORCE=1 given"; \
	    else \
	      echo "refusing to install $(VERSION): the tree has uncommitted changes,"; \
	      echo "so the stamped version would name a build nobody can get back to."; \
	      echo "Commit them, or run: make install FORCE=1"; \
	      exit 1; \
	    fi;; \
	  *) echo "version $(VERSION)";; \
	esac

install: check-stamp check-cgo build
	install -d $(DESTDIR)$(BINDIR)
	install -m 755 bin/$(APP) $(DESTDIR)$(BINDIR)/$(APP)
	@echo "installed $(VERSION) -> $(DESTDIR)$(BINDIR)/$(APP)"
	@case ":$$PATH:" in *":$(BINDIR):"*) ;; \
	  *) echo "note: $(BINDIR) is not on your PATH";; esac
	@$(MAKE) --no-print-directory stage

# stage puts a copy of the stamped binary in the pantry, so the shelf holds its
# own reader. Non-fatal by design: no pantry yet is a normal state, and failing
# an install over it would be the tail wagging the dog.
stage:
	@bash scripts/stage-binary.sh "$(PANTRY)" "bin/$(APP)" "$(VERSION)" || true

# uninstall removes ONLY what install placed. The staged copy in the pantry is
# deliberately left: it is pantry content, and the one command in this program
# that removes pantry content is an armed hard mirror (AGENTS.md principle 4).
uninstall:
	rm -f $(DESTDIR)$(BINDIR)/$(APP)
	@echo "removed $(DESTDIR)$(BINDIR)/$(APP)"
	@echo "any staged copy in the pantry is left alone — it is pantry content"

# A SEPARATE target, and that separation is the point: installing the tool must
# never quietly enrol the machine in a nightly sync. spec.md §12 keeps
# scheduling with the OS, so this writes a systemd USER timer and nothing else.
install-timer:
	@bash scripts/install-timer.sh install "$(DESTDIR)$(BINDIR)/$(APP)"

uninstall-timer:
	@bash scripts/install-timer.sh uninstall

# Separate for the same reason. INVENTORY is required, because a unit has no
# current folder to find ./inventory.yaml in; SETTINGS is optional.
install-attach:
	@bash scripts/install-attach.sh install "$(DESTDIR)$(BINDIR)/$(APP)" "$(INVENTORY)" "$(SETTINGS)"

uninstall-attach:
	@bash scripts/install-attach.sh uninstall

# An alert when a drive that should always be connected is not. No root.
install-connected:
	@bash scripts/install-connected.sh install "$(DESTDIR)$(BINDIR)/$(APP)" "$(INVENTORY)" "$(SETTINGS)"

uninstall-connected:
	@bash scripts/install-connected.sh uninstall

clean:
	rm -rf bin dist

# DEV_PUBLISH_PORTS, if set, names a JSON registry of dev ports ({"code-pantry":
# 8438, ...}); when it is set, the Makefile's PORT must agree with it. Unset,
# there is nothing to check against.
check-port:
	@r="$${DEV_PUBLISH_PORTS:-}"; \
	if [ -n "$$r" ] && [ -f "$$r" ]; then \
	  want=$$(grep -o '"code-pantry"[[:space:]]*:[[:space:]]*[0-9]*' "$$r" | grep -o '[0-9]*$$'); \
	  if [ -n "$$want" ] && [ "$$want" != "$(PORT)" ]; then \
	    echo "PORT DRIFT: registry says $$want, Makefile says $(PORT)"; exit 1; fi; \
	fi; echo "port $(PORT) ok"

dev-publish: check-port build
	@bash scripts/dev-publish.sh start $(PORT)

dev-publish-stop:
	@bash scripts/dev-publish.sh stop $(PORT)

backlog-publish:
	@bash scripts/dev-publish.sh backlog-start $(BOARD_PORT)

backlog-publish-stop:
	@bash scripts/dev-publish.sh backlog-stop $(BOARD_PORT)

# The changelog since the last release, from commit trailers. The same script writes the GitHub Release notes in CI (release.yml).
changelog:
	@bash scripts/changelog.sh
