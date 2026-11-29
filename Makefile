# The commands CLAUDE.md and the docs refer to. Carried over from
# reconcile-checks' Makefile, minus everything Windows, printing and pages;
# the tool pins are sum-app's, which can read Go 1.27.
#
# Anything added here gets a "## " comment on its target line, which is what
# "make help" reads.

GO                   := go
APP                  := agent-boot
TOOLS_DIR            := $(shell $(GO) env GOPATH)/bin
GOPLS_VERSION        ?= v0.24.0
STATICCHECK_VERSION  ?= v0.8.2

# The version stamped into a build. A release passes VERSION=vX.Y.Z
# (docs/08-install-update-and-releases.md); anything else is not a strict
# vX.Y.Z and so never updates itself.
VERSION              ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# The public half of the release signing key, as base64 of its 32 bytes, from
# release-key.pub, which a person commits once the key is made (docs/08, "The
# release signing key"). Until then builds have no key and never update. The
# self-update test passes a key of its own.
RELEASE_KEY          ?= $(shell cat release-key.pub 2>/dev/null)

LDFLAGS              := -s -w -X main.version=$(VERSION) -X main.releaseKey=$(RELEASE_KEY)

# The Go release go.mod names, exactly. CI installs it (setup-go reads
# go.mod), so the vulnerability scan and staticcheck run under it here too.
GO_MOD_RELEASE       := go$(shell awk '/^go /{print $$2}' go.mod)

.DEFAULT_GOAL := help

.PHONY: help
help: ## List every target
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z0-9_-]+:.*?## / \
		{ printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

# ---------------------------------------------------------------------------
# Navigation. Both of these are gopls, which answers from the same type
# information the compiler uses. grep is still right for a config key, a JSON
# field or a word in docs/; this is for the declaration of a Go identifier.

.PHONY: sym
sym: ## Where is a Go symbol, and what is its declaration? (make sym NAME=Updater.Apply)
	@scripts/sym "$(NAME)"

.PHONY: outline
outline: ## Every symbol in one file, with line numbers (make outline FILE=path/to/x.go)
	@if [ -z "$(FILE)" ]; then echo "usage: make outline FILE=path/to/file.go" >&2; exit 2; fi
	@command -v gopls >/dev/null || { echo "gopls is not installed. Run: make dev-tools" >&2; exit 1; }
	@gopls symbols "$(FILE)" | awk -v f="$(FILE)" ' \
		{ \
			where = $$NF; sub(/-.*/, "", where); \
			$$NF = ""; sub(/ +$$/, "", $$0); \
			printf "%-52s %s\n", f ":" where, $$0 \
		} \
	'

.PHONY: dev-tools
dev-tools: ## Install the Go tooling this Makefile navigates and checks with (gopls, staticcheck)
	@GOBIN=$(TOOLS_DIR) $(GO) install golang.org/x/tools/gopls@$(GOPLS_VERSION)
	@echo "installed $(TOOLS_DIR)/gopls ($$($(TOOLS_DIR)/gopls version | head -1))"
	@GOBIN=$(TOOLS_DIR) $(GO) install honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION)
	@echo "installed $(TOOLS_DIR)/staticcheck ($$($(TOOLS_DIR)/staticcheck -version))"
	@command -v gopls >/dev/null || echo "NOTE: $(TOOLS_DIR) is not on your PATH"

# ---------------------------------------------------------------------------
# The loop after touching Go (kronk's, as in the sibling projects): format,
# vet, staticcheck, build, test, on the package that changed.

.PHONY: go-check
go-check: ## Format, vet, staticcheck, build and test one package (make go-check PKG=./foundation/selfupdate)
	@if [ -z "$(PKG)" ]; then \
		echo "usage: make go-check PKG=./foundation/selfupdate" >&2; \
		echo "       the package you changed, not ./..." >&2; \
		exit 2; \
	fi
	@gofmt -s -w $(PKG)
	@$(GO) vet $(PKG)/...
	@if command -v staticcheck >/dev/null; then \
		GOTOOLCHAIN=$(GO_MOD_RELEASE) staticcheck $(PKG)/...; \
	else \
		echo "staticcheck is not installed; run: make dev-tools"; exit 1; \
	fi
	@$(GO) build ./...
	@GO=$(GO) scripts/go-test -race $(PKG)/...

.PHONY: vet
vet: ## go vet the whole module
	$(GO) vet ./...

.PHONY: fmt
fmt: ## Format all Go sources in place
	$(GO) fmt ./...

.PHONY: fmt-check
fmt-check: ## Fail, naming the files, if anything is not gofmt-clean
	@out=$$(gofmt -s -l .); \
	if [ -n "$$out" ]; then echo "not gofmt-clean:"; echo "$$out"; exit 1; fi

.PHONY: tidy-check
tidy-check: ## Fail if go.mod or go.sum is not tidy
	@cp go.mod go.mod.orig; cp go.sum go.sum.orig; \
	$(GO) mod tidy; \
	ok=1; cmp -s go.mod go.mod.orig && cmp -s go.sum go.sum.orig || ok=0; \
	mv go.mod.orig go.mod; mv go.sum.orig go.sum; \
	[ $$ok = 1 ] || { echo "go.mod or go.sum is not tidy; run: go mod tidy" >&2; exit 1; }

.PHONY: lint
lint: vet fmt-check ## vet + gofmt check

.PHONY: vuln-check
vuln-check: ## Check dependencies against the Go vulnerability database, under go.mod's Go release (needs network)
	GOTOOLCHAIN=$(GO_MOD_RELEASE) $(GO) tool govulncheck ./...

# EUMAEUS is the eumaeus checkout, beside this one on the development machine.
EUMAEUS ?= ../eumaeus

.PHONY: api-diff
api-diff: ## Compare the vendored eumaeus contract with $(EUMAEUS)'s (docs/05); a difference is taken by pull request
	@test -f $(EUMAEUS)/docs/openapi-workbench.yaml || { echo "no $(EUMAEUS)/docs/openapi-workbench.yaml; set EUMAEUS=" >&2; exit 1; }
	@diff -u docs/openapi-workbench.yaml $(EUMAEUS)/docs/openapi-workbench.yaml && echo "the vendored contract matches $(EUMAEUS)"

.PHONY: actionlint
actionlint: ## Check the GitHub workflows
	$(GO) tool actionlint

.PHONY: test-unit
test-unit: ## Run unit tests, with the race detector (passing packages counted, not listed)
	@GO=$(GO) scripts/go-test -race ./...

.PHONY: test
test: test-unit lint ## Everything CI runs that needs no network: unit tests + lint

# ---------------------------------------------------------------- the release key
#
# These read secrets.env, which is not in the repository; it lives in the
# password vault. They are a person's, at a terminal: .claude/settings.json
# denies them to agents (CLAUDE.md, section 6). secrets.env.example says what
# goes in the file and in what order these are run.

.PHONY: release-keygen
release-keygen: ## Make the release key: the private half into secrets.env, the public into release-key.pub (once)
	@$(GO) run ./scripts/releasekey keygen

.PHONY: release-public-key
release-public-key: ## Write release-key.pub again from secrets.env
	@$(GO) run ./scripts/releasekey public

.PHONY: release-send-secret
release-send-secret: ## Send the private half from secrets.env to the GitHub Actions secret RELEASE_SIGNING_KEY
	@$(GO) run ./scripts/releasekey check
	@$(GO) run ./scripts/releasekey secret | gh secret set RELEASE_SIGNING_KEY
	@echo "Sent. GitHub keeps it write-only: nobody, the workflow aside, can read it back."

.PHONY: release-status
release-status: ## Ready to release? secrets.env, release-key.pub, main, and the GitHub secret
	@$(GO) run ./scripts/releasekey check
	@$(GO) run ./scripts/releasekey fingerprint
	@git fetch -q origin main && git diff --quiet origin/main -- release-key.pub 2>/dev/null \
		&& git cat-file -e origin/main:release-key.pub 2>/dev/null \
		&& echo "release-key.pub is on main, as it is here." \
		|| { echo "release-key.pub is not on main as it is here: commit it by pull request." >&2; exit 1; }
	@gh secret list --json name --jq '.[].name' | grep -qx RELEASE_SIGNING_KEY \
		&& echo "The GitHub Actions secret RELEASE_SIGNING_KEY is set." \
		|| { echo "The GitHub Actions secret RELEASE_SIGNING_KEY is not set: make release-send-secret." >&2; exit 1; }

.PHONY: selfupdate-e2e
selfupdate-e2e: ## Self-update end to end, in Docker, against a fake GitHub and a throwaway key (needs Docker)
	GO=$(GO) scripts/selfupdate-e2e/run

# ---------------------------------------------------------------------------
# Building.

.PHONY: build
build: ## Build the program for this machine
	$(GO) build -ldflags='$(LDFLAGS)' -o $(APP) ./cmd/$(APP)

.PHONY: run
run: build ## Build and run the daemon against ./config.toml, with its own state (never the real install)
	@[ -f config.toml ] || { \
		echo "config.toml does not exist. Start from the documented example:" >&2; \
		echo "    cp deploy/config.example.toml config.toml" >&2; \
		exit 1; \
	}
	./$(APP) daemon --config config.toml

.PHONY: cross
cross: ## Type-check and build every release target
	@for target in linux/amd64 linux/arm64; do \
		os=$${target%/*}; arch=$${target#*/}; \
		echo "  $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -o /dev/null ./... || exit 1; \
	done

.PHONY: release-all
release-all: ## Build every release binary into dist/ (VERSION=vX.Y.Z)
	@rm -rf dist && mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		$(GO) build -trimpath -ldflags='$(LDFLAGS)' -o dist/$(APP)-linux-amd64 ./cmd/$(APP)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
		$(GO) build -trimpath -ldflags='$(LDFLAGS)' -o dist/$(APP)-linux-arm64 ./cmd/$(APP)

.PHONY: checksums
checksums: ## SHA256SUMS of everything in dist/
	cd dist && sha256sum $$(ls | grep -v '^SHA256SUMS') > SHA256SUMS
