.PHONY: build run test test-race coverage generate \
        fmt fmt-check vet lint vulncheck tidy-check \
        check tools clean clean-db

build:
	go build -o chroncal ./cmd/chroncal

run: build
	./chroncal

test:
	go test ./... -count=1

# -timeout=20m: race instrumentation multiplies the test cost, and the
# slowest packages need headroom over go test's 600s default (issue #569).
test-race:
	go test -race -count=1 -timeout=20m ./...

coverage:
	go test ./... -count=1 -coverprofile=coverage.out
	go tool cover -func=coverage.out

generate:
	sqlc generate

# --- Code quality --------------------------------------------------------

# Scope vxfmt to the Go files this repo actually tracks.
#
# A bare `find .` also sweeps gitignored third-party checkouts carrying their
# own go.mod (.crush/crush is ~480 files): `make fmt` would rewrite code this
# repo does not own and `make check` would fail on upstream formatting nobody
# here can fix. `go list ./...` fixes that but overshoots the other way — it
# reports package dirs, so a root-level or build-tag-excluded file is silently
# never formatted or checked. `git ls-files` is exactly the set we mean:
# tracked, so gitignored vendor trees are out, and complete, so nothing tracked
# escapes.
#
# Both targets refuse an empty list. vxfmt with no file arguments reads stdin,
# which in CI is /dev/null — that would make fmt-check, and therefore check,
# pass green without inspecting a single file.
#
# Paths flow through `ls-files -z | xargs -0`: an unquoted `$$files` expansion
# word-splits any path with a space, and git's core.quotePath mangling of
# non-ASCII names never reaches vxfmt as a real path.
#
# `vxfmt -check` lists each unformatted file and exits 1. It also exits
# nonzero on a parse error, so xargs fails the target either way.
GO_FILES = git ls-files -z '*.go'
# Refuse an empty list (vxfmt with no args reads stdin — a vacuous green in
# CI). One definition so the two targets can't drift.
GO_FILES_GUARD = $(GO_FILES) | grep -qz . || { echo "no tracked Go files found — run from a git checkout"; exit 1; }

fmt:
	@$(GO_FILES_GUARD); \
	$(GO_FILES) | xargs -0 go tool vxfmt -w

fmt-check:
	@$(GO_FILES_GUARD); \
	if ! $(GO_FILES) | xargs -0 go tool vxfmt -check; then \
		echo "run 'make fmt' to fix"; exit 1; \
	fi

vet:
	go vet ./...

# vxlint and vxfmt are tools of go.mod: `go tool` builds the pinned
# version, so no install step and no PATH entry is necessary. vxlint reads
# the lint section of vxc.yml. It runs the golangci-lint linters, go vet,
# and staticcheck in one pass.
lint:
	go tool vxlint

vulncheck:
	govulncheck ./...

tidy-check:
	@cp go.mod go.mod.bak && cp go.sum go.sum.bak; \
	go mod tidy; \
	diff=$$(diff go.mod go.mod.bak || true); sumdiff=$$(diff go.sum go.sum.bak || true); \
	mv go.mod.bak go.mod && mv go.sum.bak go.sum; \
	if [ -n "$$diff" ] || [ -n "$$sumdiff" ]; then \
		echo "go.mod/go.sum not tidy — run 'go mod tidy'"; exit 1; \
	fi

check: fmt-check vet lint vulncheck test-race

# Build govulncheck with the same toolchain the module targets.
# `go install pkg@latest` runs module-less and ignores this repo's
# `toolchain` directive, so a tool built under an older Go can't parse the
# newer stdlib. GOVERSION is queried inside the module, where the toolchain
# directive applies.
GOTOOLCHAIN_VER := $(shell go env GOVERSION)

tools:
	GOTOOLCHAIN=$(GOTOOLCHAIN_VER) go install golang.org/x/vuln/cmd/govulncheck@latest

# --- Housekeeping --------------------------------------------------------

# `clean` removes build outputs only. The repo-local chroncal.db is real user
# data for anyone dogfooding with CHRONCAL_DB=./chroncal.db, and there is no
# trash or backup to recover it from — deleting it as a side effect of a
# routine build clean is not a trade a Makefile gets to make. `clean-db` exists
# for when that is actually what you want.
clean:
	rm -f chroncal coverage.out

clean-db:
	rm -f chroncal.db chroncal.db-wal chroncal.db-shm
