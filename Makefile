WAILS_VERSION := v2.17.4
WAILS := .tools/wails
APP := build/bin/BQTrain.app
ARCH := $(shell go env GOARCH)
ARCHIVE := BQTrain-macOS-$(ARCH).zip

.PHONY: build dev ui tools package source notices verify check-shell check-mlx check-engine check-gguf

build: tools ui
	$(WAILS) build -s -trimpath

dev: tools
	$(WAILS) dev

tools: $(WAILS)
$(WAILS): go.mod
	mkdir -p .tools
	GOBIN="$(CURDIR)/.tools" go install github.com/wailsapp/wails/v2/cmd/wails@$(WAILS_VERSION)

frontend/node_modules/.bq-installed: frontend/package.json frontend/package-lock.json
	npm ci --prefix frontend --no-fund --no-audit
	touch $@

ui: frontend/node_modules/.bq-installed
	npm run build --prefix frontend

verify:
	plutil -lint "$(APP)/Contents/Info.plist"
	codesign --verify --deep --strict --verbose=1 "$(APP)"

package: build
	$(MAKE) verify
	ditto -c -k --keepParent --sequesterRsrc "$(APP)" "build/bin/$(ARCHIVE)"
	cd build/bin && shasum -a 256 "$(ARCHIVE)" > "$(ARCHIVE).sha256"
	$(MAKE) source

source:
	python3 scripts/distribution.py source

notices:
	python3 scripts/distribution.py notices

check-shell:
	mkdir -p frontend/dist
	touch frontend/dist/.keep
	go test -run '^Test(ColdNavigation|ConfigPreflight|ShutdownWarning|MenuProgress)$$' .
	go test -run '^Test(PrivateConfig|RuntimeSelection|LlamaSelection|SessionRotation|StudioPaths)$$' ./internal/studio
	go test -run '^TestGateway(Stream|Boundaries)$$' ./internal/gateway
	node --experimental-strip-types --test frontend/tests/workspace.test.mjs

check-engine:
	BQTRAIN_ENGINE_TEST=1 go test -count=1 -v -run '^TestManagedStudioLifecycle$$' ./internal/studio

check-mlx:
	BQTRAIN_MLX_TEST=1 go test -timeout=9m -count=1 -v -run '^TestMLXWorkflow$$' ./internal/gateway

check-gguf:
	BQTRAIN_GGUF_TEST=1 go test -timeout=9m -count=1 -v -run '^TestGGUFWorkflow$$' .
