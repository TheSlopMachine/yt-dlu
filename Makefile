PACKAGE ?= ./...
PATHS ?= .
VERSION ?= dev
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null)
ifeq ($(strip $(GIT_COMMIT)),)
GIT_COMMIT := unknown
endif
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null)
ifeq ($(strip $(BUILD_TIME)),)
BUILD_TIME := unknown
endif

PLATFORMS ?= windows/amd64 windows/386 windows/arm64 linux/amd64 linux/386 linux/arm64 linux/arm darwin/amd64 darwin/arm64 freebsd/amd64 freebsd/386 freebsd/arm64

MUTATION_DEFAULT_PACKAGES := ./media ./cache ./template ./format ./transport ./challenge ./extract/html ./extract/jsonpath ./extract/meta ./extract/manifest ./extractor ./downloader ./pipeline ./pipeline/archive
MUTATION_PACKAGES ?=
MUTATION_DIFF ?=
MUTATION_DRY_RUN ?=
MUTATION_THRESHOLD ?=
MUTATION_OUTPUT ?=
export MUTATION_PACKAGES MUTATION_DIFF MUTATION_DRY_RUN MUTATION_THRESHOLD MUTATION_OUTPUT

# Detect Go source files without spawning subshells so targets remain clean
# during the design phase and work across Windows, Linux, macOS, and FreeBSD.
rwildcard = $(foreach d,$(wildcard $(1:=/*)),$(call rwildcard,$d,$2) $(filter $(subst *,%,$2),$d))
SCAN_DIRS := $(filter-out ./.git ./build ./dist ./docs,$(wildcard ./*))
GO_FILES := $(strip $(wildcard *.go) $(foreach d,$(SCAN_DIRS),$(call rwildcard,$d,*.go)))
CMD_ENTRY := $(strip $(wildcard cmd/yt-dlu/*.go))

LDFLAGS := -s -w -buildid= -X main.Version=$(VERSION) -X main.GitCommit=$(GIT_COMMIT) -X main.BuildTime=$(BUILD_TIME)

.PHONY: help init-agents go-fmt go-fmt-check go-vet go-test go-test-race go-tidy mutation-test check-go build platforms clean

help:
	@echo "Targets:"
	@echo "  init-agents    Link .claude/skills to ../.agents/skills offline"
	@echo "  go-fmt         Format Go files with gofmt"
	@echo "  go-fmt-check   Fail if any Go file needs gofmt"
	@echo "  go-vet         Run go vet for host, Linux, macOS, FreeBSD, and Windows"
	@echo "  go-test        Run Go unit tests without cache"
	@echo "  go-test-race   Run Go tests with the race detector"
	@echo "  go-tidy        Run go mod tidy"
	@echo "  mutation-test  Run Gremlins mutation tests"
	@echo "  check-go       Run go-fmt-check, go-vet, and go-test"
	@echo "  build          Build bin/yt-dlu from ./cmd/yt-dlu"
	@echo "  platforms      Print release GOOS/GOARCH target list"
	@echo "  clean          Remove build/, bin/, and dist/"

go-fmt:
ifeq ($(GO_FILES),)
	@echo "go-fmt: skipped (no .go files yet)"
else
	gofmt -w $(PATHS)
endif

go-fmt-check:
ifeq ($(GO_FILES),)
	@echo "go-fmt-check: skipped (no .go files yet)"
else
	@unformatted="$$(gofmt -l $(PATHS))"; \
	if [ -n "$$unformatted" ]; then echo "Files need gofmt:"; echo "$$unformatted"; exit 1; fi
endif

go-vet:
ifeq ($(GO_FILES),)
	@echo "go-vet: skipped (no .go files yet)"
else
	go vet $(PACKAGE)
	GOOS=linux go vet $(PACKAGE)
	GOOS=darwin go vet $(PACKAGE)
	GOOS=freebsd go vet $(PACKAGE)
	GOOS=windows go vet $(PACKAGE)
endif

go-test:
ifeq ($(GO_FILES),)
	@echo "go-test: skipped (no .go files yet)"
else
	go test -count=1 $(PACKAGE)
endif

go-test-race:
ifeq ($(GO_FILES),)
	@echo "go-test-race: skipped (no .go files yet)"
else
	go test -count=1 -race $(PACKAGE)
endif

go-tidy:
	go mod tidy

# Before the first Go package lands, mutation-test exits cleanly with a skip
# notice. Once Go packages exist, it requires gremlins in PATH (v0.8.0 in CI).
mutation-test:
ifeq ($(GO_FILES),)
	@echo "mutation-test: skipped (no .go files yet)"
else
	@if ! command -v gremlins >/dev/null 2>&1; then \
		echo "mutation-test: gremlins not found; install github.com/go-gremlins/gremlins/cmd/gremlins@v0.8.0" >&2; \
		exit 1; \
	fi; \
	flags=""; \
	if [ -n "$$MUTATION_DIFF" ]; then flags="$$flags --diff=$$MUTATION_DIFF"; fi; \
	if [ -n "$$MUTATION_DRY_RUN" ] && [ "$$MUTATION_DRY_RUN" != "false" ]; then flags="$$flags --dry-run"; fi; \
	if [ -n "$$MUTATION_THRESHOLD" ]; then flags="$$flags --threshold-efficacy=$$MUTATION_THRESHOLD"; fi; \
	if [ -n "$$MUTATION_OUTPUT" ]; then flags="$$flags --output=$$MUTATION_OUTPUT"; fi; \
	if [ -n "$$MUTATION_PACKAGES" ]; then \
		gremlins unleash $$flags $$MUTATION_PACKAGES; \
	else \
		gremlins unleash $$flags $(MUTATION_DEFAULT_PACKAGES); \
	fi
endif

check-go: go-fmt-check go-vet go-test

build:
ifeq ($(CMD_ENTRY),)
	@echo "build: skipped (no ./cmd/yt-dlu package yet)"
else
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/yt-dlu$(if $(filter windows,$(shell go env GOOS)),.exe,) ./cmd/yt-dlu
endif

platforms:
	@echo $(PLATFORMS)

clean:
	@rm -rf bin build dist

init-agents:
	go run ./scripts/initagents
