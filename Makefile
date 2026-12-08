BINARY     := kit
OUTPUT_DIR := output
LDFLAGS    := -s -w -X main.version=dev
PKG        := ./cmd/kit

.DEFAULT_GOAL := help

.PHONY: help build test run-tests clean

help:
	@echo "Available targets:"
	@echo "  build      Build the $(BINARY) binary into $(OUTPUT_DIR)/"
	@echo "  test       Run all tests with the race detector"
	@echo "  run-tests  Alias for 'test'"
	@echo "  clean      Remove build artifacts"
	@echo "  help       Show this message (default)"

build:
	@mkdir -p $(OUTPUT_DIR)
	go build -o $(OUTPUT_DIR)/$(BINARY) -ldflags "$(LDFLAGS)" $(PKG)

test:
	go test -race ./...

run-tests: test

clean:
	rm -rf $(OUTPUT_DIR)
