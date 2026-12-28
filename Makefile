WAILS_VERSION := v2.17.4
WAILS := .tools/wails
APP := build/bin/BQTrain.app
ARCH := $(shell go env GOARCH)
PLATFORM := $(shell go env GOOS)
PYTHON ?= python3
EXE := $(if $(filter windows,$(PLATFORM)),.exe)
WAILS_FLAGS ?= $(if $(filter linux,$(PLATFORM)),-tags webkit2_41)
SERVER := build/bin/bqtraind$(EXE)
PACKAGE := $(PYTHON) scripts/distribution.py package --platform $(PLATFORM) --arch $(ARCH)

.PHONY: check-service-training check-independence build server dev ui tools package package-server source notices verify check-shell check-mlx check-engine check-gguf check-training check-torch check-training-ui check-unsloth check-compression

build: tools ui
	$(WAILS) build -s -m -trimpath $(WAILS_FLAGS)

server: ui
	mkdir -p build/bin
	go build -trimpath -buildvcs=false -ldflags "-s -w" -o "$(SERVER)" ./cmd/bqtraind

dev: tools
	$(WAILS) dev $(WAILS_FLAGS)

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
ifeq ($(PLATFORM),darwin)
	plutil -lint "$(APP)/Contents/Info.plist"
	codesign --verify --deep --strict --verbose=1 "$(APP)"
else
	go version -m "build/bin/BQTrain$(EXE)"
endif

package: build server
	$(PACKAGE)
	$(MAKE) source

package-server: server
	$(PACKAGE) --component service

source:
	$(PYTHON) scripts/distribution.py source

notices: frontend/node_modules/.bq-installed
	mkdir -p frontend/dist
	touch frontend/dist/.keep
	$(PYTHON) scripts/distribution.py notices

check-independence:
	mkdir -p frontend/dist
	touch frontend/dist/.keep
	$(PYTHON) -IB scripts/check_independence.py

check-shell:
	mkdir -p frontend/dist
	touch frontend/dist/.keep
	go test -run '^Test(ColdNavigation|ConfigPreflight|LockedWorkspaceUnchanged|LocalAlwaysOn|EngineOwnerIsolation|NativeCold|NativeModelScopeRequiresOwner)$$' .
	go test -run '^Test(PrivateConfig|RuntimeSelection|LlamaSelection|LlamaArchiveSafety)$$' ./internal/hostenv
	go test -run '^TestGateway(Stream|Boundaries)$$' ./internal/gateway
	go test -run '^Test(FreshOwnerWorkspace|LegacyOwnerContent|ProviderLegacy)$$' ./internal/native
	node --experimental-strip-types --test frontend/tests/workspace.test.mjs

check-engine:
	BQTRAIN_INSTALL_TEST=1 go test -timeout=18m -count=1 -v -run '^TestTrainingEnvironment$$' ./internal/hostenv

check-training:
	python3 -IB scripts/check_worker.py
	go test -race -count=1 -run '^TestGo(Training|MediaTraining)' ./internal/native
	node --experimental-strip-types --test frontend/src/training/training.test.mts

check-unsloth:
	BQTRAIN_UNSLOTH_TEST=1 go test -timeout=6m -count=1 -v -run '^TestUnsloth(DecisionTraining|DraftTraining|ExpertExport)$$' ./internal/native

check-compression:
	BQTRAIN_COMPRESSION_TEST=1 go test -timeout=9m -count=1 -v -run '^TestCompressionExport$$' ./internal/native

check-torch:
	BQTRAIN_TORCH_TEST=1 go test -timeout=10m -count=1 -v -run '^TestTorch(TrainingObjectives|TrainingModalities|DiffusionTraining|FlowTraining)$$' ./internal/native

# The standalone scheduler test uses a synthetic worker, no model or GPU.
check-service-training: server
	BQTRAIN_BROWSER_DISABLE_GPU=1 node scripts/smoke_web.cjs "$(SERVER)" --scheduler

check-training-ui: ui
	BQTRAIN_MLX_TEST=1 BQTRAIN_TORCH_TEST=1 BQTRAIN_UNSLOTH_TEST=1 go test -timeout=9m -count=1 -v -run '^Test(Media|Decision)?TrainingBrowser$$' .

check-mlx:
	BQTRAIN_MLX_TEST=1 go test -timeout=5m -count=1 -v -run '^TestMLXTrainingModes$$' ./internal/native
	BQTRAIN_MLX_TEST=1 go test -timeout=9m -count=1 -v -run '^TestMLXWorkflow$$' ./internal/gateway

check-gguf:
	BQTRAIN_GGUF_TEST=1 go test -timeout=9m -count=1 -v -run '^TestGGUFWorkflow$$' .
