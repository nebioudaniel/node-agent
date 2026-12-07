
.PHONY: build test vet run-agent run-coordinator web-install web-dev web-build web-lint dist
# this will make the names represent tasks,(not actual files)
build:
	go build -o bin/ ./cmd/...

test:
	go test -race ./...

vet:
	go vet ./...

run-agent:
	go run ./cmd/agent

run-coordinator:
	go run ./cmd/coordinator

# Dashboard (Next.js). It proxies /api/* to the coordinator.
web-install:
	cd web && npm install

web-dev:
	cd web && npm run dev

web-build:
	cd web && npm run build

web-lint:
	cd web && npm run lint

# Cross-compiled agent binaries + checksums. The agent is pure Go (CGO off),
# so every target builds on one machine.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
DIST ?= dist
LDFLAGS := -s -w -X main.version=$(VERSION)
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64
SHA256 := $(shell command -v sha256sum >/dev/null 2>&1 && echo sha256sum || echo shasum -a 256)

dist:
	rm -rf $(DIST)
	mkdir -p $(DIST)
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=""; \
		if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
		out="$(DIST)/node-agent-$(VERSION)-$$os-$$arch$$ext"; \
		echo "building $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath \
			-ldflags "$(LDFLAGS)" -o "$$out" ./cmd/agent || exit 1; \
	done
	cd $(DIST) && $(SHA256) node-agent-* > SHA256SUMS
	@echo "--- $(DIST) ---"
	@ls -lh $(DIST)
