.PHONY: fmt vet test build image

fmt:
	gofmt -w .

vet:
	go vet ./...

test:
	go test -race ./...

build:
	go build -o bin/vault-gate-mcp ./cmd/vault-gate-mcp

image:
	docker build -t vault-gate-mcp:local .
