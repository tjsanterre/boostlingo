.PHONY: test run lint build

build:
	go build -o bin/server ./cmd/server

test:
	go test -race ./...

run:
	go run ./cmd/server

lint:
	gofmt -l .
	go vet ./...
