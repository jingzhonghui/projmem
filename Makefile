GO ?= go
BIN_DIR ?= dist
LDFLAGS ?= -s -w

.PHONY: build test vet install clean

build:
	mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o $(BIN_DIR)/projmem ./cmd/projmem
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o $(BIN_DIR)/projmem-mcp ./cmd/projmem-mcp

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

install: build
	$(BIN_DIR)/projmem install --projmem-bin $(BIN_DIR)/projmem --mcp-bin $(BIN_DIR)/projmem-mcp

clean:
	rm -rf $(BIN_DIR)
