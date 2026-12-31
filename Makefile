include release/versions.env

JOBS ?= 4
RELEASE ?=
CENTURION_TAG ?=
EXPLORER_TAG ?=
FORMA_TAG ?=
FORMA_EXPLORER_TAG ?=
PLANAR_TAG ?=
PLANAR_EXPLORER_TAG ?=
DIST := build/dist/$(RELEASE)
CENTURION_SRC = build/src/centurion-$(CENTURION_TAG)
EXPLORER_SRC = build/src/centurion-explorer-$(EXPLORER_TAG)
FORMA_SRC = build/src/forma-$(FORMA_TAG)
FORMA_EXPLORER_SRC = build/src/forma-explorer-$(FORMA_EXPLORER_TAG)
PLANAR_SRC = build/src/planar-$(PLANAR_TAG)
PLANAR_EXPLORER_SRC = build/src/planar-explorer-$(PLANAR_EXPLORER_TAG)
LINUX_PLATFORMS := $(filter linux-%,$(PLATFORMS))
DARWIN_PLATFORMS := $(filter darwin-%,$(PLATFORMS))

# internal/install installs releases in every test and takes many minutes, so it
# runs in parts. Together they name every test: keep it so.
INSTALL_TESTS := '^TestA' '^Test[B-F]' '^Test[^A-F]'

.PHONY: help check go-check lint plugin-test release-doctor toolchain-image dist-lgs \
	dist-centurion dist-explorer dist-forma dist-planar release-manifest release \
	release-publish dist-workflows need-release need-centurion-tag need-explorer-tag \
	need-forma-tags need-planar-tag dist-planar-explorer need-planar-explorer-tag

help:
	@printf '%s\n' \
	  'make check            The Go gate, shellcheck and the plugin tests' \
	  'make plugin-test      Build lgs, then run the model-free tests of the plugin' \
	  'make go-check         gofmt, go vet, go mod verify, staticcheck and go test -race' \
	  'make lint             Run shellcheck on every script' \
	  '' \
	  'Releases (docs/release.md). Build and publish only on the owner'"'"'s go-ahead.' \
	  'make release-doctor   Check this machine can build and publish; builds nothing' \
	  'make toolchain-image  Build the Linux toolchain images' \
	  'make dist-lgs         Build lgs for every platform: RELEASE=...' \
	  'make dist-centurion   Build centurion archives: RELEASE=... CENTURION_TAG=v...' \
	  'make dist-explorer    Build Explorer archives: RELEASE=... EXPLORER_TAG=v...' \
	  'make dist-forma       Build Forma with Forma Explorer: RELEASE=... FORMA_TAG=v... FORMA_EXPLORER_TAG=v...' \
	  'make dist-planar      Build Planar archives: RELEASE=... PLANAR_TAG=v...' \
	  'make dist-planar-explorer  Build Planar Explorer archives: RELEASE=... PLANAR_EXPLORER_TAG=v...' \
	  'make dist-workflows   Pack the workflows in workflows/: RELEASE=...' \
	  'make release-manifest Write release.txt, install.sh and SHA256SUMS: RELEASE=...' \
	  'make release          Every dist target, then release-manifest' \
	  'make release-publish  Dry run of publishing RELEASE=...; PUBLISH=1 publishes' \
	  '' \
	  'PLATFORMS="$(PLATFORMS)" JOBS=$(JOBS)'

check: go-check lint plugin-test

# The plugin's model-free tests. The live ones call models: evals/settings/live.py.
plugin-test:
	go build -o build/plugin-test/lgs ./cmd/lgs
	LGS_BIN="$(CURDIR)/build/plugin-test/lgs" PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s evals/settings -t .

go-check:
	test -z "$$(gofmt -l cmd internal)" || { gofmt -l cmd internal; exit 1; }
	go vet ./...
	go mod verify
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...
	go test -race -count=1 -timeout 30m $$(go list ./... | grep -v '/internal/install$$')
	for tests in $(INSTALL_TESTS); do go test -race -count=1 -timeout 10m -run "$$tests" ./internal/install || exit 1; done

lint:
	shellcheck -s sh -x -P SCRIPTDIR install.sh release/*.sh

release-doctor:
	@sh release/doctor.sh "$(CENTURION_TAG)" "$(EXPLORER_TAG)" "$(FORMA_TAG)" "$(FORMA_EXPLORER_TAG)" "$(PLANAR_TAG)" "$(PLANAR_EXPLORER_TAG)"

toolchain-image:
	for arch in arm64 amd64; do \
	  docker buildx build --platform linux/$$arch --load \
	    --build-arg UBUNTU_IMAGE=$(UBUNTU_IMAGE) \
	    --build-arg LLVM_MAJOR=$(LLVM_MAJOR) \
	    --build-arg CMAKE_VERSION=$(CMAKE_VERSION) \
	    --build-arg CMAKE_SHA256_AARCH64=$(CMAKE_SHA256_AARCH64) \
	    --build-arg CMAKE_SHA256_X86_64=$(CMAKE_SHA256_X86_64) \
	    -t $(TOOLCHAIN_IMAGE):$(TOOLCHAIN_TAG)-$$arch release/toolchain || exit 1; \
	done

need-release:
	@test -n "$(RELEASE)" || { echo 'set RELEASE, for example RELEASE=2027.1.0' >&2; exit 1; }
need-centurion-tag:
	@test -n "$(CENTURION_TAG)" || { echo 'set CENTURION_TAG' >&2; exit 1; }
need-explorer-tag:
	@test -n "$(EXPLORER_TAG)" || { echo 'set EXPLORER_TAG' >&2; exit 1; }
need-forma-tags:
	@test -n "$(FORMA_TAG)" && test -n "$(FORMA_EXPLORER_TAG)" || { echo 'set FORMA_TAG and FORMA_EXPLORER_TAG' >&2; exit 1; }
need-planar-tag:
	@test -n "$(PLANAR_TAG)" || { echo 'set PLANAR_TAG' >&2; exit 1; }
need-planar-explorer-tag:
	@test -n "$(PLANAR_EXPLORER_TAG)" || { echo 'set PLANAR_EXPLORER_TAG' >&2; exit 1; }

# lgs, cross-compiled for every platform without containers.
dist-lgs: need-release
	mkdir -p $(DIST)
	set -e; for p in $(PLATFORMS); do \
	  os=$${p%%-*}; arch=$${p#*-}; \
	  case $$arch in x86_64) arch=amd64 ;; esac; \
	  CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath \
	    -ldflags "-s -w -X main.version=$(RELEASE)" \
	    -o $(DIST)/lgs-$$p ./cmd/lgs; \
	done

dist-centurion: need-release need-centurion-tag
	sh release/source.sh $(CENTURION_REPO) $(CENTURION_TAG) $(CENTURION_SRC) >/dev/null
	mkdir -p $(DIST)
	set -e; v=$$(echo $(CENTURION_TAG) | sed 's/^v//'); \
	for p in $(DARWIN_PLATFORMS); do \
	  JOBS=$(JOBS) sh release/build-centurion.sh $(CENTURION_SRC) $$v $$p $(DIST); \
	done; \
	for p in $(LINUX_PLATFORMS); do \
	  case $$p in linux-arm64) d=arm64 ;; linux-x86_64) d=amd64 ;; esac; \
	  docker run --rm --platform linux/$$d --user $$(id -u):$$(id -g) \
	    -e JOBS=$(JOBS) \
	    -v "$(CURDIR)/release:/release:ro" \
	    -v "$(CURDIR)/$(CENTURION_SRC):/src" \
	    -v "$(CURDIR)/$(DIST):/out" \
	    $(TOOLCHAIN_IMAGE):$(TOOLCHAIN_TAG)-$$d \
	    sh /release/build-centurion.sh /src $$v $$p /out; \
	done

dist-explorer: need-release need-explorer-tag
	sh release/source.sh $(EXPLORER_REPO) $(EXPLORER_TAG) $(EXPLORER_SRC) >/dev/null
	sh release/build-explorer.sh $(EXPLORER_SRC) $$(echo $(EXPLORER_TAG) | sed 's/^v//') $(DIST) $(PLATFORMS)

dist-forma: need-release need-forma-tags
	sh release/source.sh $(FORMA_REPO) $(FORMA_TAG) $(FORMA_SRC) >/dev/null
	sh release/source.sh $(FORMA_EXPLORER_REPO) $(FORMA_EXPLORER_TAG) $(FORMA_EXPLORER_SRC) >/dev/null
	sh release/build-forma.sh $(FORMA_SRC) $(FORMA_TAG) $(FORMA_EXPLORER_SRC) $(FORMA_EXPLORER_TAG) $(DIST) $(PLATFORMS)

dist-planar: need-release need-planar-tag
	sh release/source.sh $(PLANAR_REPO) $(PLANAR_TAG) $(PLANAR_SRC) >/dev/null
	sh release/build-planar.sh $(PLANAR_SRC) $(PLANAR_TAG) $(DIST) $(PLATFORMS)

dist-planar-explorer: need-release need-planar-explorer-tag
	sh release/source.sh $(PLANAR_EXPLORER_REPO) $(PLANAR_EXPLORER_TAG) $(PLANAR_EXPLORER_SRC) >/dev/null
	sh release/build-planar-explorer.sh $(PLANAR_EXPLORER_SRC) $$(echo $(PLANAR_EXPLORER_TAG) | sed 's/^v//') $(DIST) $(PLATFORMS)

dist-workflows: need-release
	sh release/build-workflows.sh $(RELEASE) $(DIST) $(PLATFORMS)

release-manifest: need-release
	sh release/manifest.sh $(RELEASE) $(DIST)

release: dist-lgs dist-workflows dist-centurion dist-explorer dist-forma dist-planar dist-planar-explorer
	sh release/manifest.sh $(RELEASE) $(DIST)

release-publish: need-release
	sh release/publish.sh $(RELEASE) $(DIST)
