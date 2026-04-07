BINARY  := polybot
BUILD   := go build -v -o $(BINARY) ./cmd/polybot/...
LDFLAGS := -ldflags="-s -w"

.PHONY: all build run paper lint test clean init-config

all: build

build:
	$(BUILD) $(LDFLAGS)

run: build
	./$(BINARY)

paper: build
	./$(BINARY) --config config.json

live: build
	@echo "⚠️  STARTING IN LIVE MODE — this will execute real trades"
	./$(BINARY) --live1 --live2 --live3 --config config.json

init-config: build
	./$(BINARY) init-config

lint:
	golangci-lint run ./...

test:
	go test -race -v ./...

clean:
	rm -f $(BINARY) polybot.db

deps:
	go mod tidy
	go mod download
