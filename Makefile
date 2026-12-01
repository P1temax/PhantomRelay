.PHONY: all web build build-all tauri-sidecar tauri-build macos-app test run clean

TARGET_TRIPLE := $(shell rustc -vV 2>/dev/null | sed -n 's/host: //p')
APP_NAME := PhantomRelay
APP_BUNDLE := dist/$(APP_NAME).app

all: build

web:
	cd web && npm run build

build: web
	CGO_ENABLED=0 go build -tags "with_gvisor,with_quic" -trimpath -ldflags="-s -w" -o bin/phantomrelay ./cmd/phantomrelay

# Cross-compile standalone Go core + Tauri sidecars for macOS, Linux, and Windows (amd64 & arm64)
build-all: web
	rm -rf src-tauri/binaries dist/binaries
	mkdir -p dist/binaries src-tauri/binaries
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -tags "with_gvisor,with_quic" -trimpath -ldflags="-s -w" -o src-tauri/binaries/phantomrelay-core-aarch64-apple-darwin ./cmd/phantomrelay
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -tags "with_gvisor,with_quic" -trimpath -ldflags="-s -w" -o src-tauri/binaries/phantomrelay-core-x86_64-apple-darwin ./cmd/phantomrelay
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -tags "with_gvisor,with_quic" -trimpath -ldflags="-s -w" -o src-tauri/binaries/phantomrelay-core-x86_64-unknown-linux-gnu ./cmd/phantomrelay
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -tags "with_gvisor,with_quic" -trimpath -ldflags="-s -w" -o src-tauri/binaries/phantomrelay-core-aarch64-unknown-linux-gnu ./cmd/phantomrelay
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -tags "with_gvisor,with_quic" -trimpath -ldflags="-s -w" -o src-tauri/binaries/phantomrelay-core-x86_64-pc-windows-msvc.exe ./cmd/phantomrelay
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -tags "with_gvisor,with_quic" -trimpath -ldflags="-s -w" -o src-tauri/binaries/phantomrelay-core-aarch64-pc-windows-msvc.exe ./cmd/phantomrelay
	cp src-tauri/binaries/phantomrelay-core-* dist/binaries/

tauri-sidecar: build
	mkdir -p src-tauri/binaries
	cp bin/phantomrelay src-tauri/binaries/phantomrelay-core-$(TARGET_TRIPLE)

tauri-build: tauri-sidecar
	cd src-tauri && cargo build --release --features custom-protocol

# Package native macOS PhantomRelay.app bundle with embedded Go sidecar + icon + ad-hoc codesign
macos-app: tauri-build
	rm -rf "$(APP_BUNDLE)"
	mkdir -p "$(APP_BUNDLE)/Contents/MacOS" "$(APP_BUNDLE)/Contents/Resources"
	cp src-tauri/target/release/phantomrelay-desktop "$(APP_BUNDLE)/Contents/MacOS/$(APP_NAME)"
	cp src-tauri/binaries/phantomrelay-core-$(TARGET_TRIPLE) "$(APP_BUNDLE)/Contents/MacOS/phantomrelay-core"
	chmod +x "$(APP_BUNDLE)/Contents/MacOS/$(APP_NAME)" "$(APP_BUNDLE)/Contents/MacOS/phantomrelay-core"
	cp src-tauri/icons/icon.icns "$(APP_BUNDLE)/Contents/Resources/icon.icns"
	printf '%s\n' \
		'<?xml version="1.0" encoding="UTF-8"?>' \
		'<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">' \
		'<plist version="1.0">' \
		'<dict>' \
		'  <key>CFBundleDevelopmentRegion</key><string>zh_CN</string>' \
		'  <key>CFBundleDisplayName</key><string>PhantomRelay</string>' \
		'  <key>CFBundleExecutable</key><string>PhantomRelay</string>' \
		'  <key>CFBundleIconFile</key><string>icon.icns</string>' \
		'  <key>CFBundleIdentifier</key><string>com.phantomrelay.desktop</string>' \
		'  <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>' \
		'  <key>CFBundleName</key><string>PhantomRelay</string>' \
		'  <key>CFBundlePackageType</key><string>APPL</string>' \
		'  <key>CFBundleShortVersionString</key><string>0.1.0</string>' \
		'  <key>CFBundleVersion</key><string>0.1.0</string>' \
		'  <key>LSMinimumSystemVersion</key><string>11.0</string>' \
		'  <key>NSHighResolutionCapable</key><true/>' \
		'</dict>' \
		'</plist>' > "$(APP_BUNDLE)/Contents/Info.plist"
	codesign --force --deep --sign - "$(APP_BUNDLE)"

test:
	CGO_ENABLED=0 go test -tags "with_gvisor,with_quic" -v ./...

run: build
	./bin/phantomrelay

clean:
	rm -rf bin/ dist/ web/dist/ src-tauri/binaries/ src-tauri/target/
