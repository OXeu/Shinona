COMMON_DIR ?= ../center-common
BIN ?= .tmp/bin/shinona
TMP_ROOT := $(CURDIR)/.tmp
FIND_IGNORE_RACE := $(shell find -P . -ignore_readdir_race -prune >/dev/null 2>&1 && printf '%s' -ignore_readdir_race)
export TMPDIR := $(TMP_ROOT)
export TMP := $(TMP_ROOT)
export TEMP := $(TMP_ROOT)
export GOTMPDIR := $(TMP_ROOT)

.DEFAULT_GOAL := all
.PHONY: all common common-local bootstrap scratch assets build go-build go-lint go-test web-check lint test check

all: check build

# Keep the bootstrap cache intact so Git can verify its pinned checkout.
scratch:
	mkdir -p "$(TMP_ROOT)"
	find -P "$(TMP_ROOT)" $(FIND_IGNORE_RACE) -mindepth 1 -depth ! -path "$(TMP_ROOT)/common-cache/*" \
		! -path "$(TMP_ROOT)/common" ! -path "$(TMP_ROOT)/common-local" \
		! -type d -amin +120 -mmin +120 -delete
	find -P "$(TMP_ROOT)" $(FIND_IGNORE_RACE) -mindepth 1 -depth ! -path "$(TMP_ROOT)/common-cache/*" \
		-type d -empty -amin +120 -mmin +120 -delete

common: | scratch
	node --experimental-strip-types tools/common.ts

common-local: | scratch
	node --experimental-strip-types tools/common.ts --local "$(COMMON_DIR)"

# npm ci needs the real checkout as its working directory.
bootstrap: common
	cd .tmp/common && npm ci
	npm --prefix web ci

assets: common
	npm --prefix web run build

build: common assets
	mkdir -p "$(dir $(BIN))"
	go build -tags embedweb -o "$(BIN)" ./cmd/shinona

go-build: common
	mkdir -p "$(dir $(BIN))"
	go build -o "$(BIN)" ./cmd/shinona

go-lint: common
	golangci-lint run ./cmd/... ./internal/... ./web

go-test: common
	go test -race ./...

web-check: common
	npm --prefix web run lint
	npm --prefix web run lint:unused
	npm --prefix web run lint:structure
	npm --prefix web run typecheck
	npm --prefix web test

lint: go-lint

test: go-test

check: go-lint go-test web-check
