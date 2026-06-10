.PHONY: fmt test build electron electron-dist electron-install tauri tauri-dist tauri-install roku roku-deploy precommit install-hooks

fmt:
	gofmt -w -s .

test:
	go test ./... -race -count=1 -timeout 600s

precommit: fmt
	go test ./... -race -count=1 -timeout 600s

install-hooks:
	cp scripts/pre-commit .git/hooks/pre-commit
	chmod +x .git/hooks/pre-commit

build:
	go build -o video_manger .

# Run the Electron desktop app (builds the Go binary first).
electron: build
	npm start

# Build a distributable .dmg / .app bundle.
electron-dist: build
	npm run dist

# Build and install the .app to a destination directory.
# Usage: make electron-install DEST=/Applications
#        make tauri-install    DEST=/Applications
DEST ?= $(error DEST is not set — usage: make electron-install DEST=/path/to/dir)

electron-install: electron-dist
	rm -rf "$(DEST)/Video Manager.app"
	cp -r "dist/mac/Video Manager.app" "$(DEST)/Video Manager.app"
	@echo "Installed to $(DEST)/Video Manager.app"

# Run the Tauri desktop app (builds the Go binary first).
tauri: build
	cargo tauri dev

# Build a distributable .app/.dmg.
tauri-dist: build
	cargo tauri build

# Build and install the Tauri .app to a destination directory.
# Usage: make tauri-install DEST=/Applications
tauri-install: tauri-dist
	rm -rf "$(DEST)/Video Manger.app"
	cp -r "src-tauri/target/release/bundle/macos/Video Manger.app" "$(DEST)/Video Manger.app"
	@echo "Installed to $(DEST)/Video Manger.app"

# Package the Roku BrightScript channel for sideloading.
# Roku requires the zip to be rooted at the channel contents (manifest at the
# top level, not inside a subdirectory), so we cd into roku/ before zipping.
roku:
	cd roku && zip -r ../video_manger_roku.zip manifest source components images
	@echo "Roku channel: video_manger_roku.zip"

# Sideload the channel zip to a Roku device over the local network.
# Requires the device to be in developer mode (Settings > System > Advanced >
# Developer mode) and the rokudev password you chose during setup.
#
# Usage:
#   make roku-deploy ROKU_IP=192.168.1.x ROKU_PASS=yourpassword
#   # or export them so you don't have to repeat:
#   export ROKU_IP=192.168.1.x ROKU_PASS=yourpassword
#   make roku-deploy
ROKU_IP   ?= $(error ROKU_IP is not set — usage: make roku-deploy ROKU_IP=x.x.x.x ROKU_PASS=yourpassword)
ROKU_PASS ?= $(error ROKU_PASS is not set — usage: make roku-deploy ROKU_IP=x.x.x.x ROKU_PASS=yourpassword)

roku-deploy: roku
	curl --digest -u rokudev:$(ROKU_PASS) \
	     -F "mysubmit=Install" \
	     -F "archive=@video_manger_roku.zip" \
	     http://$(ROKU_IP)/plugin_install
	@echo ""
	@echo "Deployed to http://$(ROKU_IP)"
