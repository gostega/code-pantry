APP        := code-pantry
PORT       := 8438
BOARD_PORT := 6438
VERSION    := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS    := -s -w -X main.version=$(VERSION)
GOFLAGS    := CGO_ENABLED=0

.PHONY: build test run release fmt vet clean check-cgo dev-publish dev-publish-stop backlog-publish backlog-publish-stop changelog check-port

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

clean:
	rm -rf bin dist

# house conventions §3 — the registry in the private notes is the authority.
check-port:
	@r="$${DEV_PUBLISH_PORTS:-$DEV_PUBLISH_PORTS}"; \
	if [ -f "$$r" ]; then \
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

changelog:
	@bash $$HOME/.claude/skills/conventions-audit/helpers/changelog.sh
