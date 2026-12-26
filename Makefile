PREFIX ?= $(HOME)/.local
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: all build install test vet test-lua lint clean

all: build

build:
	./scripts/install.sh --local --version "$(VERSION)"

install:
	./scripts/install.sh --prefix "$(PREFIX)" --version "$(VERSION)"

vet:
	go vet ./...

test:
	go test -race -count=1 ./...

test-lua:
	nvim --headless -u spec/minimal_init.lua --noplugin -i NONE \
	  -c "runtime! plugin/plenary.vim" \
	  -c "PlenaryBustedDirectory spec/muxgrove { minimal_init = 'spec/minimal_init.lua' }" \
	  -c "qa!"

lint:
	luacheck lua/muxgrove plugin/muxgrove.lua

clean:
	rm -f ./muxgrove
