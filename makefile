BIN := $(CURDIR)/bin

.PHONY: tools proto run test

tools:
	GOBIN=$(BIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
	GOBIN=$(BIN) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2

proto: tools
	PATH="$(BIN):$$PATH" protoc \
		--go_out=. --go_opt=paths=source_relative \
		--go-grpc_out=. --go-grpc_opt=paths=source_relative \
		proto/message.proto

run:
	go run ./cmd/bootstrap

test:
	go test ./...
