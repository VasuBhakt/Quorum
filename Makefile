# Quorum Makefile
# Standard development, testing, and build targets

.PHONY: all test lint build run e2e clean

all: test lint build

test:
	go test -v ./...

lint:
	go vet ./...

build:
	go build -v -o bin/server.exe ./agent/cmd/server

run:
	go run ./agent/cmd/server

e2e:
	go run ./agent/cmd/e2e

clean:
	rm -rf bin/
