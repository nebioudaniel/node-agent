
.PHONY: build test vet run-agent run-coordinator web-install web-dev web-build web-lint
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

# Dashboard (Next.js). It proxies /api/* to http://localhost:9090/*.
web-install:
	cd web && npm install

web-dev:
	cd web && npm run dev

web-build:
	cd web && npm run build

web-lint:
	cd web && npm run lint
