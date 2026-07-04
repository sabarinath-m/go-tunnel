# Makefile for gotunnel
# Run `make help` to see all available targets.

# Where compiled binaries land.
BIN := ./bin

# Go module path (must match go.mod).
MODULE := github.com/sabarinath/gotunnel

.PHONY: build server client test docker clean help

## build: compile both server and client binaries into ./bin/
build:
	@mkdir -p $(BIN)
	go build -o $(BIN)/server ./cmd/server
	go build -o $(BIN)/client ./cmd/client
	@echo "Built: $(BIN)/server  $(BIN)/client"

## server: run the server in local dev mode (plain HTTP on :8080)
server:
	go run ./cmd/server --port 8080

## client: run the client against localhost:3000 (dev server on :8080)
client:
	go run ./cmd/client --server ws://localhost:8080/tunnel/connect --port 3000

## test: run all tests
test:
	go test ./...

## docker: build the server Docker image tagged as gotunnel-server
docker:
	docker build -t gotunnel-server .

## clean: remove compiled binaries
clean:
	rm -rf $(BIN)

## help: show this help message
help:
	@echo "Available targets:"
	@grep -E '^## ' Makefile | sed 's/## /  /'
