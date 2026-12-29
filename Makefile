GO ?= go
PYTHON ?= python3
OUT ?= dist
TOOLS ?= $(abspath ../bin)
GOOS := $(shell $(GO) env GOOS)
GOARCH := $(shell $(GO) env GOARCH)
TAGS := desktop,production
LDFLAGS := -s -w
ifeq ($(GOOS),linux)
TAGS := $(TAGS),webkit2_41
endif
ifeq ($(GOOS),darwin)
# Wails uses UTType for the native file picker on current Apple SDKs.
export CGO_LDFLAGS := $(CGO_LDFLAGS) -framework UniformTypeIdentifiers
endif
ifeq ($(GOOS),windows)
LDFLAGS := $(LDFLAGS) -H windowsgui
EXT := .exe
endif
BINARY := $(OUT)/$(GOOS)_$(GOARCH)/trace-desktop$(EXT)

.PHONY: build check test integration ui-test run
build:
	$(GO) build -mod=readonly -trimpath -buildvcs=false -tags "$(TAGS)" -ldflags "$(LDFLAGS)" -o "$(BINARY)" .

test:
	$(GO) test -buildvcs=false -race ./...

check: test
	$(GO) vet -buildvcs=false ./...
	$(GO) mod tidy -diff
	$(GO) mod verify
	node --check frontend/app.js
	$(PYTHON) -c 'import ast,pathlib; [ast.parse(p.read_text()) for p in pathlib.Path("scripts").glob("*.py")]'
	test -z "$$(gofmt -l *.go internal)"

integration:
	$(PYTHON) -B scripts/integration.py --tools "$(TOOLS)"

ui-test:
	npm ci --ignore-scripts --no-audit --no-fund --prefix test/ui
	npm --prefix test/ui test

run: build
	"$(BINARY)" --tools "$(TOOLS)"
