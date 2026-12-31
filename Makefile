BINARY := naviclaude
PKG := ./cmd/naviclaude
PREFIX ?= $(HOME)/.local

.PHONY: build install clean run popup pin-opentunnel

OPENTUNNEL := https://github.com/anomalyco/opentunnel/releases/download
PIN := internal/remote/opentunnel.pin

build:
	go build -o $(BINARY) $(PKG)

install: build
	@mkdir -p $(PREFIX)/bin
	cp $(BINARY) $(PREFIX)/bin/$(BINARY)
	@echo "Installed to $(PREFIX)/bin/$(BINARY)"

clean:
	rm -f $(BINARY)

run: build
	./$(BINARY)

# Pins the latest OpenTunnel, which naviClaude downloads for users who have none. Try Remote with it before a release.
pin-opentunnel:
	@v=$$(curl -fsSL https://api.github.com/repos/anomalyco/opentunnel/releases/latest | sed -n 's/^ *"tag_name": *"v\([^"]*\)".*/\1/p') && \
	test -n "$$v" && sums=$$(curl -fsSL "$(OPENTUNNEL)/v$$v/SHA256SUMS") && \
	printf '%s\n%s\n' "$$v" "$$sums" > $(PIN) && echo "Pinned OpenTunnel $$v"
	go test ./internal/remote -run TestThePin

popup: build install
	tmux display-popup -E -w 85% -h 85% $(PREFIX)/bin/$(BINARY)
