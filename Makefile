SHELL := /usr/bin/env bash
.DEFAULT_GOAL := help

ROOT := $(CURDIR)
CGO_ENABLED := 0
VERSION ?= dev
ARCH ?= $(shell uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
OPEN ?= 1
SERVE_ADDR ?= 127.0.0.1:8420
SIGN_KEY_PATH ?= $(HOME)/.config/mycode-signing/mycode-client-ed25519.key
LDFLAGS := -s -w -X main.version=$(VERSION)
PROD_TAGS ?= mygo_noinspector,mygo_nodownload
PROD_TAG_FLAGS := $(if $(strip $(PROD_TAGS)),-tags "$(PROD_TAGS)")

GO_ENV := CGO_ENABLED=$(CGO_ENABLED)
CACHE_DIR := .cache
DYLIB_CACHE := $(CACHE_DIR)/libghostty-vt-darwin-$(ARCH).dylib
APP_BUILD := build/MyCode.app
APP_INSTALL := /Applications/MyCode.app

.PHONY: help gate archcheck vet test test-race test-plugins bench-performance fmt tidy \
	dev run-serve build build-serve build-all build-linux build-linux-arm64 \
	plugins plugin-keygen app-mac install-mac package-mac clean clean-cache

help: ## Show available Makefile targets
	@echo "mycode Makefile (Zero-CGO · Pure-Go Native GPU Desktop + Headless mycode-serve)"
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z0-9_-]+:.*?## / { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

gate: archcheck vet test test-plugins ## Run full archcheck, vet, unit/UI, and official plugin verification gate

archcheck: ## Enforce static AST architectural import boundaries
	@$(GO_ENV) go test -count=1 ./tools/archcheck/...

vet: ## Run go vet across all packages (CGO_ENABLED=0)
	@$(GO_ENV) go vet ./...

test: ## Run all unit and headless UI tests
	@$(GO_ENV) go test -count=1 ./...

test-race: ## Run all tests with race detector
	@go test -race -count=1 ./...

test-plugins: ## Run SDK & all official plugin tests, packaging, and signing checks
	@./scripts/test-plugins.sh

bench-performance: ## Run repeatable offline storage, diff, stream, and page benchmarks
	@./scripts/benchmark-performance.sh "$(BENCH_OUTPUT)"

fmt: ## Format all Go source files with gofmt
	@gofmt -s -w .

tidy: ## Tidy go.mod / go.sum
	@$(GO_ENV) go mod tidy

dev: ## Run MyCode native desktop workspace directly
	@$(GO_ENV) go run .

run-serve: build-serve ## Build and run headless mycode-serve daemon locally
	@./bin/mycode-serve --addr "$(SERVE_ADDR)"

build: ## Build native desktop binary into bin/mycode
	@mkdir -p bin
	@$(GO_ENV) go build $(PROD_TAG_FLAGS) -trimpath -ldflags "$(LDFLAGS)" -o bin/mycode .

build-serve: ## Build zero-GUI headless daemon into bin/mycode-serve
	@mkdir -p bin
	@$(GO_ENV) go build -trimpath -ldflags "$(LDFLAGS)" -o bin/mycode-serve ./cmd/mycode-serve

build-all: build build-serve ## Build both desktop and headless serve binaries

build-linux: ## Cross-compile zero-CGO Linux amd64 desktop + serve binaries
	@mkdir -p bin
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(PROD_TAG_FLAGS) -trimpath -ldflags "$(LDFLAGS)" -o bin/mycode-linux-amd64 .
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/mycode-serve-linux-amd64 ./cmd/mycode-serve

build-linux-arm64: ## Cross-compile zero-CGO Linux arm64 desktop + serve binaries
	@mkdir -p bin
	@CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(PROD_TAG_FLAGS) -trimpath -ldflags "$(LDFLAGS)" -o bin/mycode-linux-arm64 .
	@CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/mycode-serve-linux-arm64 ./cmd/mycode-serve

plugins: ## Package and sign official client .mcpkg plugin catalog into build/catalog
	@./scripts/package-plugins.sh --out build/catalog --goos darwin --goarch $(ARCH) --prune

plugin-keygen: ## Generate local Ed25519 signing keypair for client plugins
	@mkdir -p "$$(dirname "$(SIGN_KEY_PATH)")"
	@$(GO_ENV) go run ./tools/pluginpack -keygen "$(SIGN_KEY_PATH)"

$(DYLIB_CACHE):
	@mkdir -p $(CACHE_DIR)
	@PLUGIN_DIR=$$($(GO_ENV) go list -f '{{.Dir}}' github.com/egoist/mygo/plugins/terminal); \
	MANIFEST="$$PLUGIN_DIR/mygo-plugin.json"; \
	COUNT=$$(plutil -extract libraries raw -expect array -o - "$$MANIFEST"); \
	FOUND=0; \
	for ((i = 0; i < COUNT; i++)); do \
	  if [[ "$$(plutil -extract "libraries.$$i.name" raw -expect string -o - "$$MANIFEST")" == "libghostty-vt" ]]; then \
	    ENTRY="libraries.$$i.files.darwin-$(ARCH)"; \
	    URL=$$(plutil -extract "$$ENTRY.url" raw -expect string -o - "$$MANIFEST"); \
	    SHA=$$(plutil -extract "$$ENTRY.sha256" raw -expect string -o - "$$MANIFEST"); \
	    echo "==> Caching libghostty-vt (darwin/$(ARCH))"; \
	    curl --fail --silent --show-error --location --max-time 120 --output "$(DYLIB_CACHE).tmp" "$$URL"; \
	    printf '%s  %s\n' "$$SHA" "$(DYLIB_CACHE).tmp" | shasum -a 256 -c -; \
	    mv "$(DYLIB_CACHE).tmp" "$(DYLIB_CACHE)"; \
	    FOUND=1; \
	    break; \
	  fi; \
	done; \
	if [[ "$$FOUND" != "1" ]]; then echo "Missing libghostty-vt in $$MANIFEST" >&2; exit 1; fi

app-mac: $(DYLIB_CACHE) plugins ## Build native macOS build/MyCode.app bundle with libghostty-vt & plugins
	@rm -rf "$(APP_BUILD)"
	@mkdir -p "$(APP_BUILD)/Contents/MacOS" "$(APP_BUILD)/Contents/Resources/catalog"
	@cp "$(DYLIB_CACHE)" "$(APP_BUILD)/Contents/Resources/libghostty-vt.dylib"
	@cp build/catalog/*.mcpkg build/catalog/catalog.json build/catalog/SHA256SUMS.txt "$(APP_BUILD)/Contents/Resources/catalog/"
	@cp LICENSE "$(APP_BUILD)/Contents/Resources/LICENSE"
	@if [[ -f assets/licenses/ghostty.txt ]]; then cp assets/licenses/ghostty.txt "$(APP_BUILD)/Contents/Resources/LICENSE.libghostty-vt"; fi
	@echo "==> Building MyCode.app ($(VERSION), darwin/$(ARCH))"
	@$(GO_ENV) GOOS=darwin GOARCH=$(ARCH) go build $(PROD_TAG_FLAGS) -trimpath -ldflags "$(LDFLAGS)" -o "$(APP_BUILD)/Contents/MacOS/MyCode" .
	@chmod +x "$(APP_BUILD)/Contents/MacOS/MyCode"
	@if command -v swiftc >/dev/null 2>&1 && [[ -f tools/speech-helper/main.swift ]]; then \
	  echo "==> Building mycode-speech-helper (darwin/$(ARCH))"; \
	  swiftc -O -framework AVFoundation -framework Speech tools/speech-helper/main.swift -o "$(APP_BUILD)/Contents/MacOS/mycode-speech-helper"; \
	  chmod +x "$(APP_BUILD)/Contents/MacOS/mycode-speech-helper"; \
	fi
	@if [[ -f assets/icon.png ]]; then \
	  ICONSET=$$(mktemp -d)/AppIcon.iconset; \
	  mkdir -p "$$ICONSET"; \
	  sips -z 16 16     assets/icon.png --out "$$ICONSET/icon_16x16.png"      >/dev/null; \
	  sips -z 32 32     assets/icon.png --out "$$ICONSET/icon_16x16@2x.png"   >/dev/null; \
	  sips -z 32 32     assets/icon.png --out "$$ICONSET/icon_32x32.png"      >/dev/null; \
	  sips -z 64 64     assets/icon.png --out "$$ICONSET/icon_32x32@2x.png"   >/dev/null; \
	  sips -z 128 128   assets/icon.png --out "$$ICONSET/icon_128x128.png"    >/dev/null; \
	  sips -z 256 256   assets/icon.png --out "$$ICONSET/icon_128x128@2x.png" >/dev/null; \
	  sips -z 256 256   assets/icon.png --out "$$ICONSET/icon_256x256.png"    >/dev/null; \
	  sips -z 512 512   assets/icon.png --out "$$ICONSET/icon_256x256@2x.png" >/dev/null; \
	  sips -z 512 512   assets/icon.png --out "$$ICONSET/icon_512x512.png"    >/dev/null; \
	  cp assets/icon.png "$$ICONSET/icon_512x512@2x.png"; \
	  iconutil -c icns "$$ICONSET" -o "$(APP_BUILD)/Contents/Resources/AppIcon.icns"; \
	  rm -rf "$$(dirname "$$ICONSET")"; \
	fi
	@PLIST_VER="$(VERSION)"; PLIST_VER="$${PLIST_VER#v}"; PLIST_VER="$${PLIST_VER%%-*}"; \
	if [[ ! "$$PLIST_VER" =~ ^[0-9]+(\.[0-9]+){1,2}$$ ]]; then PLIST_VER="0.1.0"; fi; \
	printf '%s\n' \
	  '<?xml version="1.0" encoding="UTF-8"?>' \
	  '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">' \
	  '<plist version="1.0">' \
	  '<dict>' \
	  '  <key>CFBundleDevelopmentRegion</key><string>en</string>' \
	  '  <key>CFBundleDisplayName</key><string>MyCode</string>' \
	  '  <key>CFBundleExecutable</key><string>MyCode</string>' \
	  '  <key>CFBundleIconFile</key><string>AppIcon</string>' \
	  '  <key>CFBundleIdentifier</key><string>com.xiaoxi.mycode</string>' \
	  '  <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>' \
	  '  <key>CFBundleName</key><string>MyCode</string>' \
	  '  <key>CFBundlePackageType</key><string>APPL</string>' \
	  "  <key>CFBundleShortVersionString</key><string>$$PLIST_VER</string>" \
	  "  <key>CFBundleVersion</key><string>$$PLIST_VER</string>" \
	  '  <key>LSMinimumSystemVersion</key><string>13.0</string>' \
	  '  <key>NSHighResolutionCapable</key><true/>' \
	  '  <key>NSMicrophoneUsageDescription</key><string>MyCode uses the microphone for real-time voice input in the chat composer.</string>' \
	  '  <key>NSSpeechRecognitionUsageDescription</key><string>MyCode uses Apple Speech Recognition to transcribe your voice into prompt text.</string>' \
	  '  <key>NSSupportsAutomaticGraphicsSwitching</key><true/>' \
	  '</dict>' \
	  '</plist>' > "$(APP_BUILD)/Contents/Info.plist"
	@if [[ -f "$(APP_BUILD)/Contents/MacOS/mycode-speech-helper" ]]; then \
	  codesign --force --sign - "$(APP_BUILD)/Contents/MacOS/mycode-speech-helper"; \
	fi
	@codesign --force --sign - "$(APP_BUILD)/Contents/Resources/libghostty-vt.dylib"
	@codesign --force --deep --sign - "$(APP_BUILD)"
	@codesign --verify --deep --strict "$(APP_BUILD)"

install-mac: app-mac ## Build and install MyCode.app into /Applications (OPEN=1 launches app)
	@if pgrep -f "$(APP_INSTALL)/Contents/MacOS/MyCode" >/dev/null 2>&1; then \
	  pkill -TERM -f "$(APP_INSTALL)/Contents/MacOS/MyCode" >/dev/null 2>&1 || true; \
	  for _ in 1 2 3 4 5 6 7 8 9 10; do \
	    pgrep -f "$(APP_INSTALL)/Contents/MacOS/MyCode" >/dev/null 2>&1 || break; \
	    sleep 0.2; \
	  done; \
	  pkill -KILL -f "$(APP_INSTALL)/Contents/MacOS/MyCode" >/dev/null 2>&1 || true; \
	fi
	@rm -rf "$(APP_INSTALL)"
	@ditto "$(APP_BUILD)" "$(APP_INSTALL)"
	@touch "$(APP_INSTALL)"
	@echo "==> Installed $(APP_INSTALL)"
	@if [[ "$(OPEN)" == "1" ]]; then open "$(APP_INSTALL)"; fi

package-mac: ## Package distributable macOS .zip and .dmg into dist/
	@./scripts/package-macos.sh "$(VERSION)" "$(ARCH)" dist

clean: ## Remove build artifacts (bin/, build/, dist/)
	@rm -rf bin build dist

clean-cache: clean ## Remove build artifacts and cached libghostty-vt binaries (.cache/)
	@rm -rf "$(CACHE_DIR)"
