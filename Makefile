BIN      := xs
PKG      := ./cmd/xs
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
PREFIX   ?= $(HOME)/.local
LDFLAGS  := -s -w -X xs/internal/cli.version=$(VERSION)

.PHONY: build test install clean

build:
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) $(PKG)

test:
	go vet ./...
	go test -race ./...

install: build
	install -d $(PREFIX)/bin
	install -m 0755 $(BIN) $(PREFIX)/bin/$(BIN)

clean:
	rm -f $(BIN)
