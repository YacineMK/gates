BIN  := $(CURDIR)/bin
ADDR ?= :50051
DB   ?= db/db

.DEFAULT_GOAL := help
.PHONY: help tools proto build run test race fmt vet check tidy clean

help: ## Show available targets
	@grep -E '^[a-z]+:.*## ' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "  %-8s %s\n", $$1, $$2}'

tools: ## Install the protoc Go plugins into ./bin
	GOBIN=$(BIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
	GOBIN=$(BIN) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2

proto: tools ## Regenerate Go code from proto/message.proto
	PATH="$(BIN):$$PATH" protoc \
		--go_out=. --go_opt=paths=source_relative \
		--go-grpc_out=. --go-grpc_opt=paths=source_relative \
		proto/message.proto

build: ## Build the server to ./bin/bootstrap
	go build -o $(BIN)/bootstrap ./cmd/bootstrap

run: ## Run the server (override with ADDR=... DB=...)
	go run ./cmd/bootstrap -addr "$(ADDR)" -db "$(DB)"

test: ## Run tests
	go test ./...

race: ## Run tests with the race detector
	go test -race ./...

fmt: ## Format Go code
	gofmt -w cmd internal pkg

vet: ## Run go vet
	go vet ./...

check: vet test race ## Run vet, tests and race tests (use -j3 for parallel)

tidy: ## Tidy go.mod and go.sum
	go mod tidy

clean: ## Remove ./bin (keeps the database)
	rm -rf $(BIN)
