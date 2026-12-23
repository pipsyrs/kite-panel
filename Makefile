# MAJOR.MINOR.PATCH lives in the VERSION file; CHANGELOG.md lists what changed.
VERSION ?= $(shell cat VERSION)
LDFLAGS := -s -w -X main.Version=$(VERSION)
# Release builds embed the ed25519 update key: make release PUBKEY=<base64>
ifdef PUBKEY
LDFLAGS += -X github.com/kitepanel/kitepanel/internal/updater.PublicKey=$(PUBKEY)
endif
GOFLAGS := -trimpath
export CGO_ENABLED=0

.PHONY: all web build agent test dev-panel dev-agent dev-web dev-tarball dev-server dev-server-update dev-server-down release clean

all: build

web:
	cd web && npm ci && npm run build

build: web
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o bin/kitepanel ./cmd/kitepanel
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o bin/kite-agent-linux-amd64 ./cmd/kite-agent

agent:
	GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o bin/kite-agent-linux-amd64 ./cmd/kite-agent
	GOARCH=arm64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o bin/kite-agent-linux-arm64 ./cmd/kite-agent

test:
	go vet ./...
	go test ./...
	cd web && npx tsc -b && npm test

# Development: controller on https://localhost:7800, Vite on http://localhost:5173
dev-panel:
	go run ./cmd/kitepanel serve -data ./.dev-data -addr 127.0.0.1:7800 -dev-origin localhost:5173

dev-agent:
	KITE_AGENT_FS_SANDBOX=$(CURDIR)/.dev-data/fs go run ./cmd/kite-agent run --dry-run --config ./.dev-data/agent.json

dev-web:
	cd web && npm run dev

# Local test server (real nginx, PHP, MySQL, Docker... in an Ubuntu container): see scripts/dev-server.sh
DEV_ARCH := $(shell go env GOARCH)
dev-tarball:
	@test -d web/node_modules || (cd web && npm ci)
	cd web && npm run build
	mkdir -p dist-dev/$(DEV_ARCH)
	GOARCH=$(DEV_ARCH) go build $(GOFLAGS) -ldflags "-s -w -X main.Version=$(VERSION)-dev" -o dist-dev/$(DEV_ARCH)/kitepanel ./cmd/kitepanel
	GOARCH=$(DEV_ARCH) go build $(GOFLAGS) -ldflags "-s -w -X main.Version=$(VERSION)-dev" -o dist-dev/$(DEV_ARCH)/kite-agent-linux-$(DEV_ARCH) ./cmd/kite-agent
	tar -C dist-dev/$(DEV_ARCH) -czf dist-dev/kitepanel_linux_$(DEV_ARCH).tar.gz kitepanel kite-agent-linux-$(DEV_ARCH)

dev-server: dev-tarball
	scripts/dev-server.sh up

dev-server-update: dev-tarball
	scripts/dev-server.sh update

dev-server-down:
	scripts/dev-server.sh down

# Release tarballs for amd64/arm64, the same bytes for the same commit, Go and Node version; the updater checks the VERSION file inside (sign each with scripts/sign-release.sh)
release:
	@test -n "$(PUBKEY)" || { echo "error: PUBKEY is required (make release PUBKEY=<base64>)" >&2; exit 1; }
	@$(MAKE) --no-print-directory web
	@for arch in amd64 arm64; do \
		mkdir -p dist/$$arch; \
		GOARCH=$$arch go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/$$arch/kitepanel ./cmd/kitepanel; \
		GOARCH=$$arch go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/$$arch/kite-agent-linux-$$arch ./cmd/kite-agent; \
		echo "$(VERSION)" > dist/$$arch/VERSION; \
		tar -C dist/$$arch --sort=name --owner=0 --group=0 --numeric-owner --mode=u=rwX,go=rX \
			--mtime="@$$(git log -1 --format=%ct)" -cf - VERSION kitepanel kite-agent-linux-$$arch | gzip -9n > dist/kitepanel_linux_$$arch.tar.gz; \
	done
	node scripts/sbom.mjs dist/amd64/kitepanel dist/amd64/kite-agent-linux-amd64 > dist/kitepanel_sbom.cdx.json

clean:
	rm -rf bin dist dist-dev web/dist .dev-data
