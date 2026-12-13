SHELL := /bin/bash
.PHONY: dev build build-serve test test-plugins plugins plugin-keygen vet install-mac app-mac clean

VERSION ?= dev
ARCH ?= $(shell uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
OPEN ?= 1

CACHE_DIR := .cache
DYLIB_CACHE := $(CACHE_DIR)/libghostty-vt-darwin-$(ARCH).dylib
APP_BUILD := build/MyCode.app
APP_INSTALL := /Applications/MyCode.app

dev:
	CGO_ENABLED=0 go run .

build:
	@mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/mycode .

build-serve:
	@mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/mycode-serve ./cmd/mycode-serve

vet:
	CGO_ENABLED=0 go vet ./...

test:
	CGO_ENABLED=0 go test -count=1 ./...

test-plugins:
	./scripts/test-plugins.sh

plugins:
	./scripts/package-plugins.sh --out build/catalog --goos darwin --goarch $(ARCH) --prune

plugin-keygen:
	CGO_ENABLED=0 go run ./tools/pluginpack -keygen ~/.config/mycode-signing/mycode-client-ed25519.key

$(DYLIB_CACHE):
	@mkdir -p $(CACHE_DIR)
	@PLUGIN_DIR=$$(CGO_ENABLED=0 go list -f '{{.Dir}}' github.com/egoist/mygo/plugins/terminal); \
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

app-mac: $(DYLIB_CACHE) plugins
	@rm -rf "$(APP_BUILD)"
	@mkdir -p "$(APP_BUILD)/Contents/MacOS" "$(APP_BUILD)/Contents/Resources/catalog"
	@cp "$(DYLIB_CACHE)" "$(APP_BUILD)/Contents/Resources/libghostty-vt.dylib"
	@cp build/catalog/*.mcpkg build/catalog/catalog.json build/catalog/SHA256SUMS.txt "$(APP_BUILD)/Contents/Resources/catalog/"
	@cp LICENSE "$(APP_BUILD)/Contents/Resources/LICENSE"
	@if [[ -f assets/licenses/ghostty.txt ]]; then cp assets/licenses/ghostty.txt "$(APP_BUILD)/Contents/Resources/LICENSE.libghostty-vt"; fi
	@echo "==> Building MyCode.app ($(VERSION), darwin/$(ARCH))"
	@CGO_ENABLED=0 GOOS=darwin GOARCH=$(ARCH) go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o "$(APP_BUILD)/Contents/MacOS/MyCode" .
	@chmod +x "$(APP_BUILD)/Contents/MacOS/MyCode"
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
	  '  <key>NSSupportsAutomaticGraphicsSwitching</key><true/>' \
	  '</dict>' \
	  '</plist>' > "$(APP_BUILD)/Contents/Info.plist"
	@codesign --force --sign - "$(APP_BUILD)/Contents/Resources/libghostty-vt.dylib"
	@codesign --force --deep --sign - "$(APP_BUILD)"
	@codesign --verify --deep --strict "$(APP_BUILD)"

install-mac: app-mac
	@osascript -e 'tell application "MyCode" to quit' >/dev/null 2>&1 || true
	@sleep 0.3
	@rm -rf "$(APP_INSTALL)"
	@ditto "$(APP_BUILD)" "$(APP_INSTALL)"
	@echo "==> Installed $(APP_INSTALL)"
	@if [[ "$(OPEN)" == "1" ]]; then open "$(APP_INSTALL)"; fi

clean:
	rm -rf bin build dist
