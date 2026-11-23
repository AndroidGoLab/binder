.PHONY: specs generate cli readme test e2e e2e-bindercli vet build lint clean \
       bindercli list-commands check-generated release proofs difftest javaparser \
       gralloc-bridge

# Select materialized module packages, not raw overlay or pinned AOSP inputs.
# Example: ./android/gui is checked; ./native_impls/android/gui is not standalone.
define select-go-packages
dirs=$$(go list -e $(1) -f '{{.Dir}}' ./...) || exit $$?; \
packages=$$(printf '%s\n' "$$dirs" | awk -v root="$$(pwd -P)/" '\
	index($$0, root) == 1 { \
		dir = substr($$0, length(root) + 1); \
		if (dir !~ /^(native_impls|tools\/pkg\/3rdparty(-api35)?)(\/|$$)/) print "./" dir; \
	}') || exit $$?; \
if [ -z "$$packages" ]; then echo "no module Go packages selected" >&2; exit 1; fi
endef

# --- Android NDK / GrapheneOS paths ---

NDK          := $(HOME)/Android/Sdk/ndk/28.0.13004108
NDK_CC       := $(NDK)/toolchains/llvm/prebuilt/linux-x86_64/bin/x86_64-linux-android35-clang++
GRAPHENEOS   := /home/streaming/grapheneos
HIDL_GEN     := $(GRAPHENEOS)/out/soong/.intermediates

# --- Spec-first pipeline ---

# Baseline 3rdparty directory for param version diffing (API 35).
BASELINE_3RDPARTY := tools/pkg/3rdparty-api35
BASELINE_API := 35

# Baseline flags: pass only if the baseline submodule directory exists.
BASELINE_FLAGS := $(if $(wildcard $(BASELINE_3RDPARTY)/*),-baseline-3rdparty $(BASELINE_3RDPARTY) -baseline-api $(BASELINE_API) -baseline-corpus-version api35)
TYPE_BINDINGS := -type-bindings tools/cmd/aidl2spec/type-bindings.yaml -corpus-version current
CODEC_CONFINEMENT := -codec-confinement tools/cmd/java2spec/codec-confinement.yaml -corpus-version current

# Extract specs from AIDL sources.
specs:
	go run ./tools/cmd/aidl2spec -3rdparty tools/pkg/3rdparty -output specs/ $(TYPE_BINDINGS) $(BASELINE_FLAGS)
	go run ./tools/cmd/java2spec -3rdparty tools/pkg/3rdparty -config tools/cmd/java2spec/constants.yaml -output specs/ $(CODEC_CONFINEMENT)

# Extract specs with multi-version AOSP transaction code tables.
specs-versions:
	go run ./tools/cmd/aidl2spec -3rdparty tools/pkg/3rdparty -output specs/ -versions $(TYPE_BINDINGS) $(BASELINE_FLAGS)
	go run ./tools/cmd/java2spec -3rdparty tools/pkg/3rdparty -config tools/cmd/java2spec/constants.yaml -output specs/ $(CODEC_CONFINEMENT)

# Generate all Go code from specs.
generate: specs
	go run ./tools/cmd/spec2go -specs specs/ -output . -native-impls native_impls/ -smoke-tests -codes-output binder/versionaware/codes_gen.go

# Generate bindercli commands from specs.
cli: specs
	go run ./tools/cmd/spec2cli -specs specs/ -output cmd/bindercli/ -native-impls native_impls/

# Generate README from specs.
readme: specs
	go run ./tools/cmd/spec2readme -specs specs/ -output README.md

# --- Parser ---

# Regenerate ANTLR Java parser (requires Java 11+).
javaparser:
	cd tools/pkg/javaparser && ./generate.sh

# --- Proofs ---

# Build Lean 4 proofs (requires elan/lake toolchain).
proofs:
	cd proofs && lake build

# Run differential tests comparing Go against Lean oracle.
difftest: proofs
	go test -v ./tests/differential/

# --- Testing ---

# Run unit tests.
test:
	$(call select-go-packages); go test -v -race $$packages

# Run E2E tests on a connected device via adb.
e2e:
	@mkdir -p build
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -tags e2e -c -buildmode=pie -o build/e2e_test ./tests/e2e/
	patchelf --set-interpreter /system/bin/linker64 \
		--replace-needed libdl.so.2 libdl.so \
		--replace-needed libpthread.so.0 libc.so \
		--replace-needed libc.so.6 libc.so \
		build/e2e_test
	adb push build/e2e_test /data/local/tmp/
	adb shell /data/local/tmp/e2e_test -test.v -test.timeout 300s

# Run bindercli E2E tests via emulator.
e2e-bindercli:
	go test -tags e2e ./tests/e2e/... -run TestBindercli -v -timeout 300s

# --- Build ---

# Run go vet on all packages.
vet:
	$(call select-go-packages); go vet $$packages

# Build all commands, tools, and examples.
build:
	@mkdir -p build
	@for d in tools/cmd/*/; do echo "Building $$d..."; go build -o "build/$$(basename $$d)" "./$$d"; done
	@for d in cmd/*/; do echo "Building $$d..."; go build -o "build/$$(basename $$d)" "./$$d"; done
	@for d in examples/*/; do echo "Building $$d..."; go build -o "build/$$(basename $$d)" "./$$d"; done

# Build bindercli release binaries.
release:
	@mkdir -p build
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o build/bindercli-linux-arm64 ./cmd/bindercli/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o build/bindercli-linux-amd64 ./cmd/bindercli/

# Build the bindercli tool.
bindercli:
	@mkdir -p build
	go build -o build/bindercli ./cmd/bindercli

# Run linter.
lint:
	$(call select-go-packages,-tags=e2e); golangci-lint run $$packages

# List all available bindercli subcommands.
list-commands:
	go run ./cmd/bindercli --help 2>&1 | grep '^ ' | awk '{print $$1}'

# Verify generated code against an isolated snapshot of the current worktree.
check-generated:
	go run ./tools/cmd/check-generated

# Remove generator-owned outputs while preserving handwritten files and overlays.
clean:
	go run ./tools/cmd/check-generated -clean
