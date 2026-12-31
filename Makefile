.PHONY: test-gosx-worklet test-director build-worklets test grammar test-kernel test-golden test-alloc test-timing grammar-check probe-wasm build build-kernel-wasm build-loudness-wasm test-kernel-wasm test-parity test-loudness build-phrase-wasm test-phrase-wasm test-midi-virtual test-wasm test-browser test-browser-soak budget-size budget-browser release-cpu-report engine-metrics test-engine-measurements test-chord-wasm test-worklet-negotiation
.PHONY: build-band-wasm build-keys-wasm test-keys-wasm build-vocals-wasm build-modular-wasm build-keys-modular-wasm test-tinygo-digests

export GOWORK := off

# Tests and builds write no run lines into the checkout (examples/.cicada, for
# one). A test of the run log turns telemetry on itself, in a temporary folder.
export CICADA_TELEMETRY ?= off

# The official SDK stays in build output and is copied into exported plugins.
.PHONY: build-wam2 test-wam2
build-wam2: build-kernel-wasm build-vocals-wasm
	npm install --prefix build/wam2-sdk --ignore-scripts --no-package-lock --no-save @webaudiomodules/sdk@0.0.12

test-wam2: build-wam2
	node --test host/wam2/processor.test.cjs host/wam2/message-drain.test.cjs
	go test ./host/wam2 ./cmd/cicada -run WAM2 -count=1
	go test -tags browser ./cmd/cicada -run '^TestBrowserWAM2$$' -count=1 -timeout=3m -v

.PHONY: test-chord-wasm
.PHONY: build-core build-workstation build-workstation-release test-workstation

# Keep a TinyGo/Binaryen regression from consuming the full CI job budget.
KERNEL_WASM_BUILD_TIMEOUT ?= 180s
# Keep the core's standard library identical across host compilers and runners.
KERNEL_WASM_GO_VERSION ?= go1.25.6
# Size optimization keeps the richer bounded voice engine within its existing
# download budget. Audio parity and browser callback budgets gate this build.
# A second Binaryen invocation folds code after the initial optimization.
KERNEL_WASM_OPT ?= z
KERNEL_WASM_BINARYEN_FLAGS ?= -Oz --converge --strip-producers --strip-target-features

# Binaryen may be installed separately from TinyGo. The desktop packager
# accepts the same override for an executable outside PATH.
WASMOPT ?=
export WASMOPT

# Bulk-memory copies keep the shared schedule inside the existing size budget.
# Append +simd128 when measuring WebAssembly vector instructions.
KERNEL_WASM_LLVM_FEATURES ?= +bulk-memory,+bulk-memory-opt

# Redirect measurements outside the checkout; see docs/manual/engine-metrics.md.
ENGINE_METRICS_ARGS ?=

test: test-build-tools
	go test ./... -count=1
	$(MAKE) test-apply-work
	node --test cmd/cicada/studio-chord-grid.test.cjs cmd/cicada/browser_cpu_node.test.cjs scripts/demo-browser/soak-timing.test.cjs scripts/demo-browser/server-url.test.cjs cmd/cicada/state-poll.test.cjs cmd/cicada/source-written.test.cjs cmd/cicada/audio-sync-client.test.cjs cmd/cicada/studio-send.test.cjs cmd/cicada/studio-waiting.test.cjs cmd/cicada/transport-order.test.cjs cmd/cicada/studio-library.test.cjs host/web/capture.test.cjs host/web/capture-contract.test.cts
	node host/web/chord_capability_test.cjs
	node --test host/web/render-quantum.test.cjs host/web/scene-tempo.test.cjs

.PHONY: test-ci-core test-ci-core-fast test-ci-core-slow test-ci-core-node test-cmd-shard test-cmd-shard-check

# CI runs ./cmd/cicada in parallel shards (see scripts/cmdshard), so the core
# target covers every other package. It skips TestRenderPathsAgree, which CI
# runs in its own job (make test-render-paths). `make test` still runs everything.
# Both Go versions split the core suite into two parallel jobs:
# test-ci-core-fast (everything but the two slowest packages) and
# test-ci-core-slow (render and phrase, 541 s and 460 s of test time on 12
# December, which held the single job over the 20-minute rule).
CORE_SLOW_PKGS := m31labs.dev/cicada/render m31labs.dev/cicada/phrase

# Measure callback deadlines without other package tests competing for CPU.
CORE_TIMING_PKG := m31labs.dev/cicada/cmd/cicada-band-bank

test-ci-core: test-ci-core-fast test-ci-core-slow

test-ci-core-fast: test-build-tools
	go test $(CORE_TIMING_PKG) -count=1
	go test $$(go list ./... | grep -v -x -e 'm31labs.dev/cicada/cmd/cicada' $(foreach p,$(CORE_SLOW_PKGS) $(CORE_TIMING_PKG),-e '$(p)')) -count=1
	$(MAKE) test-apply-work
	$(MAKE) --no-print-directory test-ci-core-node

test-ci-core-slow:
	go test $(CORE_SLOW_PKGS) -skip '^TestRenderPathsAgree$$' -count=1

test-ci-core-node:
	node --test cmd/cicada/studio-chord-grid.test.cjs cmd/cicada/browser_cpu_node.test.cjs scripts/demo-browser/soak-timing.test.cjs scripts/demo-browser/server-url.test.cjs cmd/cicada/state-poll.test.cjs cmd/cicada/source-written.test.cjs cmd/cicada/audio-sync-client.test.cjs cmd/cicada/studio-send.test.cjs cmd/cicada/studio-waiting.test.cjs cmd/cicada/transport-order.test.cjs cmd/cicada/studio-library.test.cjs host/web/capture.test.cjs host/web/capture-contract.test.cts
	node host/web/chord_capability_test.cjs
	node --test host/web/render-quantum.test.cjs host/web/scene-tempo.test.cjs

.PHONY: test-build-tools
test-build-tools:
	python3 -B -m unittest discover -s scripts -p 'build_tools_test.py'

# SHARD=k/N runs shard k of N; SHARDS=N checks that N shards cover every test once.
SHARD ?= 1/3
SHARDS ?= 3
test-cmd-shard:
	go run ./scripts/cmdshard run $(SHARD)

test-cmd-shard-check:
	go run ./scripts/cmdshard check $(SHARDS)

.PHONY: test-audio-ideation test-editor-transcription test-record-worklet

test-audio-ideation:
	go test ./host/transcription -count=1 -v

test-editor-transcription:
	go test ./cmd/cicada -run 'Test.*Transcri' -count=1
	node --test cmd/cicada/studio-transcribe.test.cjs
	cd workstation && go test ./... -run 'Test.*Transcri' -count=1

test-record-worklet:
	node --test host/web/capture.test.cjs cmd/cicada/studio-capture.test.cjs cmd/cicada/studio-transcribe.test.cjs

engine-metrics:
	GOMAXPROCS=1 go run ./cmd/cicada-engine-metrics $(ENGINE_METRICS_ARGS)

grammar:
	go generate ./notation

grammar-check:
	mkdir -p build
	go run ./cmd/cicada-grammar -bin build/cicada.bin -sample examples/first-acid.cicada > build/grammar-doctor.txt
	cmp build/cicada.bin notation/cicada.bin
	go test ./language/... -count=1

build: build-core build-workstation
	@if command -v "$(firstword $(CC))" >/dev/null; then \
		$(MAKE) --no-print-directory build-plugin-worker; \
	fi

.PHONY: build-plugin-worker build-clap-freeze
# Optional CLAP and VST3 host. Keep the worker name for older clients.
CLAP_INCLUDE ?= tools/clap-freeze/include
PLUGIN_OUTPUT_DIR ?= build
PLUGIN_OS ?= $(shell go env GOOS)
PLUGIN_LIBS_linux = -ldl -lm
PLUGIN_LIBS_darwin = -framework CoreFoundation -framework AudioToolbox
PLUGIN_LIBS_windows = -lshell32
PLUGIN_SUFFIX_windows = .exe
build-plugin-worker:
	test -f "$(CLAP_INCLUDE)/clap/clap.h"
	mkdir -p "$(PLUGIN_OUTPUT_DIR)"
	$(CC) -std=c11 -O2 -Wall -Wextra -I"$(CLAP_INCLUDE)" tools/clap-freeze/worker.c $(PLUGIN_LIBS_$(PLUGIN_OS)) -o "$(PLUGIN_OUTPUT_DIR)/cicada-clap-worker$(PLUGIN_SUFFIX_$(PLUGIN_OS))"
	cp tools/clap-freeze/include/LICENSE "$(PLUGIN_OUTPUT_DIR)/LICENSE-CLAP"
	cp tools/clap-freeze/include/vst3/LICENSE.txt "$(PLUGIN_OUTPUT_DIR)/LICENSE-VST3"

build-clap-freeze: build-plugin-worker
	go build -o build/cicada-clap-freeze ./cmd/cicada-clap-freeze

# Standalone Kuda + Shimu build. Reuse the checked-in score grammar.
# The converter and the app are both compiled by the same Kuda compiler.
# Extract the tested inputs from sibling Git repositories without changing
# their current branches. An explicit root opts into local source edits.
KUDA_REV := 220e8e54ff501c7ceb833b731aa200ae9c5d540c
SHIMU_REV := $(shell sed -n 's|^shimu = "github.com/odvcencio/shimu@\([a-f0-9]*\)"$$|\1|p' cmd/cicada-kuda/kuda.toml)
# Bootstrap the native compiler once per pinned revision, entirely in Kuda.
# The seed only builds stage one. Later stages must agree byte for byte.
KUDA_COMPILER_REV := 0032f14e6a7bda07226d5bb0b4bca764db742663
KUDA_SEED ?= kuda
KUDA_TARGET ?= native
KUDA_CROSS ?= kuda-stage0
ifndef KUDA
KUDA := build/kuda-compiler-$(KUDA_COMPILER_REV)/kuda
kuda-grammar: $(KUDA)
$(KUDA):
	mkdir -p "$(@D)"
	@set -eu; tmp=$$(mktemp -d "$(@D)/bootstrap.XXXXXXXX"); \
	git -C ../kuda archive $(KUDA_COMPILER_REV) -- 'kudac/*.kd' kudac/standalone/native.libs \
		emit/native/linux.kd grammar/kuda.rules ':(glob)stdlib/*.kd' ':(glob)x/*.kd' > "$$tmp/src.tar"; \
	tar -xf "$$tmp/src.tar" -C "$$tmp"; \
	(cd "$$tmp" && "$(KUDA_SEED)" build --target=native --bundle kudac/standalone/native.libs -o stage1 kudac/standalone && \
		./stage1 build --target=native --bundle kudac/standalone/native.libs -o stage2 kudac/standalone && \
		./stage2 build --target=native -o stage3 kudac/standalone && cmp stage2 stage3); \
	mv "$$tmp/stage3" "$@"
endif

# The native backend creates a new file. Publish only successful builds.
define build_kuda
	@set -eu; tmp=$$(mktemp -d build/kuda-build.XXXXXXXX); \
	"$(KUDA)" build --target=$(KUDA_TARGET) $(3) -o "$$tmp/program" $(2); \
	mv "$$tmp/program" "$(1)"; \
	if [ -f "$$tmp/program.kdreceipt.json" ]; then mv "$$tmp/program.kdreceipt.json" "$(1).kdreceipt.json"; \
	else rm -f "$(1).kdreceipt.json"; fi; rmdir "$$tmp"
endef
.PHONY: build-kuda build-kuda-arm64 build-kuda-windows test-kuda kuda-grammar kuda-inputs

ifndef KUDA_ROOT
KUDA_ROOT := build/kuda-input-$(KUDA_REV)
kuda-inputs:
	mkdir -p "$(KUDA_ROOT)"
	git -C ../kuda archive $(KUDA_REV) -- cmd/kuda-pack cmd/kuda-grammar grammar/kuda.bin \
		kudac/ast.kd kudac/gtsv3.kd kudac/sexpr.kd lib/gzip/gzip.kd lib/request/request.kd \
		lib/fileedit/fileedit.kd stdlib/core.kd stdlib/math.kd stdlib/media.kd \
		stdlib/sci.kd stdlib/text.kd > "$(KUDA_ROOT)/inputs.tar"
	tar -xf "$(KUDA_ROOT)/inputs.tar" -C "$(KUDA_ROOT)"
endif

kuda-grammar: kuda-inputs
	mkdir -p build/kuda-parser
	$(call build_kuda,build/kuda-grammar,"$(KUDA_ROOT)/cmd/kuda-grammar")
	./build/kuda-grammar --self-test
	./build/kuda-grammar --embed notation/cicada.bin > build/kuda-parser/grammar.tmp
	mv build/kuda-parser/grammar.tmp build/kuda-parser/grammar.kd
	cp "$(KUDA_ROOT)/kudac/gtsv3.kd" build/kuda-parser/gtsv3.kd.tmp
	mv build/kuda-parser/gtsv3.kd.tmp build/kuda-parser/gtsv3.kd
	cp "$(KUDA_ROOT)/kudac/sexpr.kd" build/kuda-parser/sexpr.kd.tmp
	mv build/kuda-parser/sexpr.kd.tmp build/kuda-parser/sexpr.kd

# Keep the canonical Kuda kernels as the only source of DSP code. Select
# entry points from each file and resolve their transitive dependencies.
PACK = ./build/kuda-pack build/kuda.gtsv3raw
KERNELS = kernel/internal/kudadsp
define pack_module
	$(PACK) "$(1)" --map std lib --local-tables $(3) > "$(2).tmp"
	mv "$(2).tmp" "$(2)"
endef

.PHONY: kuda-shimu kuda-dsp
# Select the published Kuda modules used by the native CLI and Studio.
# Exclude unrelated Shimu applications and their capability requirements.
SHIMU_MODULES := audio/wav/wav.kd audio/wav/reader.kd audio/levels/levels.kd \
	audio/flac/frame.kd audio/flac/prediction.kd audio/flac/stream.kd \
	audio/playback/playback.kd web/audio/module.kd web/audio/host.kd web/audio/processor.kd \
	web/audio/host/main.kd web/audio/processor/main.kd web/audio/record.kd \
	web/audio/record/main.kd web/audio/capture/main.kd
kuda-shimu:
	mkdir -p build/kuda-shimu
ifdef SHIMU_ROOT
	tar -cf build/kuda-shimu/inputs.tar -C "$(SHIMU_ROOT)" $(SHIMU_MODULES)
else
	git -C ../shimu archive $(SHIMU_REV) -- $(SHIMU_MODULES) > build/kuda-shimu/inputs.tar
endif
	tar -xf build/kuda-shimu/inputs.tar -C build/kuda-shimu

kuda-dsp: kuda-grammar kuda-shimu
	# Include the shared parser files symlinked from the packer directory.
	$(call build_kuda,build/kuda-pack,"$(KUDA_ROOT)/cmd/kuda-pack"$(if $(filter native,$(KUDA_TARGET)),/*.kd))
	./build/kuda-grammar "$(KUDA_ROOT)/grammar/kuda.bin" > build/kuda.gtsv3raw.tmp
	mv build/kuda.gtsv3raw.tmp build/kuda.gtsv3raw
	./build/kuda-pack build/kuda.gtsv3raw --self-test
	mkdir -p build/kuda-libraries
	./build/kuda-pack --embed libraries \
		starter/first-song examples/first-song/main.cicada \
		std/keys/cicada.mod project/std/keys/cicada.mod \
		std/keys project/std/keys/keys.cicada \
		std/synth/cicada.mod project/std/synth/cicada.mod \
		std/synth project/std/synth/synth.cicada \
		std/transitions/cicada.mod project/std/transitions/cicada.mod \
		std/transitions project/std/transitions/transitions.cicada \
		std/drums/cicada.mod project/std/drums/cicada.mod \
		std/drums project/std/drums/drums.cicada \
		std/fx/cicada.mod project/std/fx/cicada.mod \
		std/fx project/std/fx/fx.cicada \
		std/dynamics/cicada.mod project/std/dynamics/cicada.mod \
		std/dynamics project/std/dynamics/dynamics.cicada \
		std/presets/cicada.mod project/std/presets/cicada.mod \
		std/presets project/std/presets/presets.cicada \
		std/palette/cicada.mod project/std/palette/cicada.mod \
		std/palette project/std/palette/palette.cicada \
		std/drum-machines/cicada.mod project/std/drum-machines/cicada.mod \
		std/drum-machines project/std/drum-machines/machines.cicada \
		std/afterglow/cicada.mod project/std/afterglow/cicada.mod \
		std/afterglow project/std/afterglow/afterglow.cicada \
		std/racks/cicada.mod project/std/racks/cicada.mod \
		std/racks project/std/racks/racks.cicada \
		std/dx/cicada.mod project/std/dx/cicada.mod \
		std/dx project/std/dx/dx.cicada > build/kuda-libraries/scores.tmp
	mv build/kuda-libraries/scores.tmp build/kuda-libraries/scores.kd
	mkdir -p build/kuda-lib/request build/kuda-lib/fileedit build/kuda-lib/gzip
	cp "$(KUDA_ROOT)/lib/gzip/gzip.kd" build/kuda-lib/gzip/gzip.kd.tmp
	mv build/kuda-lib/gzip/gzip.kd.tmp build/kuda-lib/gzip/gzip.kd
	cp "$(KUDA_ROOT)/lib/fileedit/fileedit.kd" build/kuda-lib/fileedit/fileedit.kd.tmp
	mv build/kuda-lib/fileedit/fileedit.kd.tmp build/kuda-lib/fileedit/fileedit.kd
	cp "$(KUDA_ROOT)/lib/request/request.kd" build/kuda-lib/request/request.kd.tmp
	mv build/kuda-lib/request/request.kd.tmp build/kuda-lib/request/request.kd
	mkdir -p build/kuda-lib/math build/kuda-lib/core build/kuda-lib/media build/kuda-lib/sci build/kuda-lib/text
	mkdir -p build/kuda-dsp/graphdsp build/kuda-dsp/kudadsp build/kuda-dsp/effectsdsp build/kuda-dsp/proeffectsdsp build/kuda-dsp/sendfxdsp
	mkdir -p build/kuda-dsp/wavesdsp build/kuda-dsp/grainsdsp build/kuda-dsp/pianodsp build/kuda-dsp/voicesdsp build/kuda-dsp/synthdsp build/kuda-dsp/pcmdsp build/kuda-dsp/mixingdsp
	$(call pack_module,$(KUDA_ROOT)/stdlib/math.kd,build/kuda-lib/math/math.kd)
	$(call pack_module,$(KUDA_ROOT)/stdlib/core.kd,build/kuda-lib/core/core.kd)
	$(call pack_module,$(KUDA_ROOT)/stdlib/media.kd,build/kuda-lib/media/media.kd,DitherSeed NextTPDF SkipTPDF QuantizePCM16 QuantizePCM24)
	mkdir -p build/kuda-dsp/loudnessdsp
	$(call pack_module,$(KERNELS)/loudness.kd,build/kuda-dsp/loudnessdsp/loudness.kd,LoudnessPeakFixed LoudnessBlockFixed)
	mkdir -p build/kuda-dsp/tapedsp build/kuda-dsp/modeleddsp
	$(call pack_module,$(KERNELS)/tape.kd,build/kuda-dsp/tapedsp/tape.kd,TapeInterleaved)
	$(call pack_module,$(KERNELS)/modeled.kd,build/kuda-dsp/modeleddsp/modeled.kd,ModeledBlock BatteryBlock)
	mkdir -p build/kuda-dsp/studiofxdsp
	$(call pack_module,$(KERNELS)/studiofx.kd,build/kuda-dsp/studiofxdsp/studiofx.kd,StudioReverbBlock StudioDelayInterleaved)
	mkdir -p build/kuda-dsp/modeldsp
	$(call pack_module,$(KERNELS)/model.kd,build/kuda-dsp/modeldsp/model.kd,AmpFixed DdspFixed)
	mkdir -p build/kuda-dsp/analogdsp
	$(call pack_module,$(KERNELS)/analog.kd,build/kuda-dsp/analogdsp/analog.kd,AnalogBlock)
	mkdir -p build/kuda-dsp/pluckeddsp
	$(call pack_module,$(KERNELS)/plucked.kd,build/kuda-dsp/pluckeddsp/plucked.kd,PluckedTrigger PluckedRelease PluckedBlock)
	mkdir -p build/kuda-dsp/percdsp
	$(call pack_module,$(KERNELS)/perc.kd,build/kuda-dsp/percdsp/perc.kd,PercControls OrchVoiceBlock OrchMix HandLane HandMix HandMixFlat HarpTune)
	mkdir -p build/kuda-dsp/vocalwinddsp build/kuda-dsp/banddsp build/kuda-dsp/solodsp
	$(call pack_module,$(KERNELS)/vocalwind.kd,build/kuda-dsp/vocalwinddsp/vocalwind.kd,WindBlock ChoirBlock PrepareChoirVoice PrepareWindVoice)
	$(call pack_module,$(KERNELS)/band.kd,build/kuda-dsp/banddsp/band.kd,ChimeBlock AttackBlock BowedBlock BrassBlock)
	$(call pack_module,$(KERNELS)/solo.kd,build/kuda-dsp/solodsp/solo.kd,SoloControls BowBlock ChamberBlock WorldBlock WorldTune BowTick)
	$(call pack_module,$(KERNELS)/waves.kd,build/kuda-dsp/wavesdsp/waves.kd,WaveTrigger WaveRelease WaveFrames)
	$(call pack_module,$(KERNELS)/grains.kd,build/kuda-dsp/grainsdsp/grains.kd,GranularBlock)
	$(call pack_module,$(KERNELS)/piano.kd,build/kuda-dsp/pianodsp/piano.kd,PianoBlock)
	$(call pack_module,$(KERNELS)/voices.kd,build/kuda-dsp/voicesdsp/voices.kd,FmTrigger FmNoteOff FmPedalUp FmBlock PolyTrigger PolyNoteOff PolyPedalUp PolyBlock EpTrigger EpNoteOff EpBlock ClavTrigger ClavNoteOff ClavBlock OrganTrigger OrganNoteOff OrganBlock StringToneBlock StringEnsembleBuffers SamplePcm SampleHold SampleTail SampleAdd SampleLayers SampleWindow SampleSinc SampleStride)
	$(call pack_module,$(KERNELS)/synth.kd,build/kuda-dsp/synthdsp/synth.kd,DrumControls DrumHit DrumMix Sines Sines64 SweepEnvelope SweepPole LadderBlock Tanh PitchScale)
	$(call pack_module,$(KERNELS)/mixing.kd,build/kuda-dsp/mixingdsp/mixing.kd,Accumulate MixTrack TrimInput Limit Stereo SendPair PostFader BusFader MixTapped ReturnSend ReturnInputs)
	$(call pack_module,$(KERNELS)/effects.kd,build/kuda-dsp/effectsdsp/effects.kd,Width Compress StudioCompress Deess AmpInput AmpSaturate Transient)
	$(call pack_module,$(KERNELS)/sendfx.kd,build/kuda-dsp/sendfxdsp/sendfx.kd,DelayInterleaved ReverbBlock)
	$(call pack_module,$(KERNELS)/proeffects.kd,build/kuda-dsp/proeffectsdsp/proeffects.kd,GuardedWidth Gate Clip Clip2xInterleaved StereoEq MidSide StudioLimiterBank DynamicEq Multiband Phaser StudioEq StudioPhaser)
	$(call pack_module,$(KUDA_ROOT)/stdlib/sci.kd,build/kuda-lib/sci/sci.kd,IFFTWithStageRoots KaiserHalfbandF64 LerpF64 BiquadStepF64 BilerpF64)
	$(call pack_module,$(KUDA_ROOT)/stdlib/text.kd,build/kuda-lib/text/text.kd,ParseF64Prefix ParseF64Scaled ParseU64 ParseF32Prefix SplitNextEnd)
	$(call pack_module,$(KERNELS)/graph.kd,build/kuda-dsp/graphdsp/graph.kd,AcidWave Add Subtract Divide Clamp Noise QualityAdsr QualitySvf Delay Comb WavePoints TableWave TableCurve GraphPitch Lfo ChorusInterleaved)
	$(call pack_module,$(KERNELS)/dsp.kd,build/kuda-dsp/kudadsp/dsp.kd,Upsample64 Decimate64 AcidFilter AcidOutput Saturate Crush DriveShape DriveTone DriveRamp UpsamplePre Decimate StudioDrive Product Oscillator Blend RingPair Resonator GuitarBlock CabinetBlock)
	$(call pack_module,$(KERNELS)/pcm.kd,build/kuda-dsp/pcmdsp/pcm.kd)

# Compile the same Shimu block used by the native tests into the browser
# module. Place it alongside module.kd for the comparison compilers.
.PHONY: kuda-monitor
KUDA_MONITOR := build/kuda-shimu/web/audio
KUDA_ASSET := $(if $(filter native,$(KUDA_TARGET)),--embed playback.wasm=$(KUDA_MONITOR)/playback.wasm \
	--embed monitor.js=$(KUDA_MONITOR)/monitor.js --embed processor.js=$(KUDA_MONITOR)/processor.js \
	--embed record.js=$(KUDA_MONITOR)/record.js --embed capture.js=$(KUDA_MONITOR)/capture.js \
	--embed placement.js=$(KUDA_MONITOR)/placement.js)
kuda-monitor: kuda-shimu kuda-grammar
	@set -eu; tmp=$$(mktemp -d build/kuda-monitor.XXXXXXXX); \
	trap 'rm -f "$$tmp/playback.wasm" "$$tmp/monitor.js" "$$tmp/processor.js" "$$tmp/record.js" "$$tmp/capture.js" "$$tmp/placement.js"; rmdir "$$tmp"' EXIT; \
	"$(KUDA)" build --target=wasm32 build/kuda-shimu/audio/playback/playback.kd "$$tmp/playback.wasm"; \
	"$(KUDA)" build --target=browser "$(KUDA_MONITOR)/host/main.kd" "$$tmp/monitor.js"; \
	"$(KUDA)" build --target=browser "$(KUDA_MONITOR)/processor/main.kd" "$$tmp/processor.js"; \
	"$(KUDA)" build --target=browser "$(KUDA_MONITOR)/record/main.kd" "$$tmp/record.js"; \
	"$(KUDA)" build --target=browser "$(KUDA_MONITOR)/capture/main.kd" "$$tmp/capture.js"; \
	"$(KUDA)" build --target=browser cmd/cicada-kuda/browser/placement/main.kd "$$tmp/placement.js"; \
	mv "$$tmp/playback.wasm" "$$tmp/monitor.js" "$$tmp/processor.js" "$$tmp/record.js" "$$tmp/capture.js" "$$tmp/placement.js" "$(KUDA_MONITOR)/"

build-kuda: kuda-dsp kuda-monitor
	$(call build_kuda,build/cicada-kuda,cmd/cicada-kuda,$(KUDA_ASSET))

# Keep the Darwin compiler and its staged dependencies out of the other
# targets. The helper runs the ordinary build-kuda recipe in a private tree.
.PHONY: build-kuda-macos test-kuda-macos
build-kuda-macos test-kuda-macos:
	python3 scripts/build-kuda-macos.py "$(KUDA_SEED)" "$(KUDA_COMPILER_REV)" "$(SHIMU_REV)" $(if $(filter test-kuda-macos,$@),--test)

# Run the grammar and DSP tools on the host, cross-compile only the app.
build-kuda-arm64: kuda-dsp kuda-monitor
	$(call build_kuda,build/cicada-kuda-arm64,cmd/cicada-kuda,--platform=linux/arm64 $(KUDA_ASSET))

build-kuda-windows: kuda-dsp kuda-monitor
	$(call build_kuda,build/cicada-kuda-windows-amd64.exe,cmd/cicada-kuda,--platform=windows/amd64 $(KUDA_ASSET))

STUDIO_TEST_PORT ?= 18461
KUDA_SCORE_GLOB ?= *.cicada
# Wait for this process to bind before addressing its port. A busy port
# fails the test without sending edits to a different Studio session.
define studio_functions
stop_studio() { if [ -n "$$pid" ]; then kill "$$pid" 2>/dev/null || true; wait "$$pid" 2>/dev/null || true; pid=; fi; }; \
start_studio() { \
	: >"$$log"; \
	studio_app=$$1; studio_file=$$2; shift 2; \
	"$$studio_app" studio "$$studio_file" --port "$(STUDIO_TEST_PORT)" "$$@" >"$$log" 2>&1 & pid=$$!; \
	i=0; until grep -q 'Cicada Studio  http://' "$$log"; do \
		if ! kill -0 "$$pid" 2>/dev/null || [ "$$i" -ge 100 ]; then cat "$$log" >&2; exit 1; fi; \
		i=$$((i+1)); sleep 0.05; \
	done; \
}
endef

# The native corpus checks run without a second compiler or a C toolchain.
.PHONY: build-kuda-native-tests test-kuda-native-scores test-kuda-native-studio-scores
build-kuda-native-tests: build-kuda
	$(call build_kuda,build/check-recording,cmd/cicada-kuda/tests/recording)
	$(call build_kuda,build/check-session,cmd/cicada-kuda/tests/session)

test-kuda-native-scores test-kuda-native-studio-scores: build-kuda-native-tests
test-kuda-native-scores test-kuda-native-studio-scores: score_backends = kuda
test-kuda-native-studio-scores: compare_studio = native

# Compare native Kuda with two compiler backends on the same Kuda source.
.PHONY: build-kuda-score-tests test-kuda-scores test-kuda-studio-scores
build-kuda-score-tests: build-kuda-native-tests
	"$(KUDA_CROSS)" build --no-cache --target=bin --cc=ftlc -o build/cicada-ftlc cmd/cicada-kuda
	"$(KUDA_CROSS)" build --no-cache --target=bin --cc=clang -o build/cicada-clang cmd/cicada-kuda

test-kuda-studio-scores: compare_studio = yes
test-kuda-scores test-kuda-studio-scores: score_backends = kuda ftlc clang
test-kuda-scores test-kuda-studio-scores: build-kuda-score-tests

test-kuda-scores test-kuda-studio-scores test-kuda-native-scores test-kuda-native-studio-scores:
	@set -eu; tmp=$$(mktemp -d); log="$$tmp/studio.log"; pid=; \
	$(studio_functions); \
	trap 'stop_studio; rm -f "$$tmp/kuda.wav" "$$tmp/ftlc.wav" "$$tmp/clang.wav" "$$tmp/scores" "$$log"; rmdir "$$tmp"' EXIT; \
	git ls-files -- '$(KUDA_SCORE_GLOB)' > "$$tmp/scores"; \
	count=0; fixtures=0; \
	while IFS= read -r path; do \
		score="$$path"; mode=$$(./build/check-recording --expect "$$path"); \
		case "$$path" in \
			examples/keys/sampled/*) score="build/keys-pinned/$${path##*/}" ;; \
			assets/sampler/*) score="build/verified-samples/$$path" ;; \
		esac; \
		if [ "$$score" != "$$path" ]; then \
			if [ -f "$$score" ]; then cmp "$$path" "$$score"; else score="$$path"; fi; \
		fi; \
		echo "$$path"; \
		if [ "$$mode" = fixture ]; then \
			for cc in $(score_backends); do \
				code=0; "./build/cicada-$$cc" check "$$score" --json >/dev/null || code=$$?; test "$$code" = 1; \
			done; \
			fixtures=$$((fixtures + 1)); continue; \
		fi; \
		if [ "$(compare_studio)" = native ]; then \
			./build/cicada-kuda render "$$score" -o "$$tmp/kuda.wav" >/dev/null; \
			start_studio ./build/cicada-kuda "$$score"; \
			./build/check-session "$(STUDIO_TEST_PORT)" --snapshot "$$tmp/kuda.wav"; \
			stop_studio; \
		elif [ "$(compare_studio)" = yes ]; then \
			./build/cicada-clang render "$$score" -o "$$tmp/clang.wav" >/dev/null; \
			start_studio ./build/cicada-kuda "$$score"; \
			base="http://127.0.0.1:$(STUDIO_TEST_PORT)"; \
			curl --noproxy '*' -fsS "$$base/preview.wav?r=1" | cmp "$$tmp/clang.wav" -; \
			curl --noproxy '*' -fsS "$$base/score.cicada?r=1" | \
				curl --noproxy '*' -fsS -H "Origin: $$base" -d 'action=format&revision=1' --data-urlencode 'source@-' "$$base/api/v1/score" >/dev/null; \
			curl --noproxy '*' -fsS "$$base/export.wav" | cmp "$$tmp/clang.wav" -; \
			stop_studio; \
		else \
			for cc in $(score_backends); do \
				"./build/cicada-$$cc" render "$$score" --bits 32 --dither=false -o "$$tmp/$$cc.wav" >/dev/null; \
			done; \
			if [ "$(score_backends)" != kuda ]; then \
				cmp "$$tmp/ftlc.wav" "$$tmp/clang.wav"; \
				cmp "$$tmp/kuda.wav" "$$tmp/clang.wav"; \
			fi; \
			./build/check-recording "$$tmp/kuda.wav" "$$mode"; \
		fi; \
		rm -f "$$tmp/kuda.wav" "$$tmp/ftlc.wav" "$$tmp/clang.wav"; \
		count=$$((count + 1)); \
	done < "$$tmp/scores"; \
	echo "$$count verified renders, $$fixtures negative or non-standalone inputs"; \
	if [ "$$count" -eq 0 ]; then echo "Choose at least one playable score with KUDA_SCORE_GLOB." >&2; exit 1; fi

# Whole-file hashes measure compatibility with the previous renderer.
# Keep them separate from the notation, signal and file format tests.
.PHONY: test-kuda-compat
test-kuda-compat: build-kuda
	"$(KUDA)" run cmd/cicada-kuda/tests/drums -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/keys -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/acid -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/strip -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/engine -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/drums_kit -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_guitar -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_extra -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_modal -- --compat
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_texture -- --compat

.PHONY: test-kuda-studio bench-kuda-playback
test-kuda-studio: build-kuda
	@set -eu; tmp=$$(mktemp -d); log="$$tmp/studio.log"; pid=; \
	$(studio_functions); \
	take="$$tmp/cicada-take-932b9068900234e559b366eaf9c2cc1cdfc437665b5d4ca526a78d14415e72f3.wav"; \
	trap 'stop_studio; rm -f "$$log" "$$tmp/main.cicada" "$$tmp/main.cicada.cues" "$$tmp/seek.wav" "$$tmp/seek.dsp" "$$take" "$$tmp/session" "$$tmp/session.kdreceipt.json"; rmdir "$$tmp"' EXIT; \
	"$(KUDA)" build --target=$(KUDA_TARGET) -o "$$tmp/session" cmd/cicada-kuda/tests/session; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$(KUDA)" run cmd/cicada-kuda/tests/streaming -- "$(STUDIO_TEST_PORT)"; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)"; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --takes; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --trim; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --comp; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --limits; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --loop; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --groups; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --gain; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --record-gain; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --mix-lanes; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --cue-lanes; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --split; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --group-parts; \
	stop_studio; \
	start_studio ./build/cicada-kuda examples/first-song/main.cicada; \
	"$(KUDA)" run cmd/cicada-kuda/tests/mixer -- "$(STUDIO_TEST_PORT)"; \
	stop_studio; \
	cp examples/first-song/main.cicada "$$tmp/main.cicada"; \
	start_studio ./build/cicada-kuda "$$tmp/main.cicada" --write; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" "$$tmp/main.cicada"; \
	stop_studio; cmp examples/first-song/main.cicada "$$tmp/main.cicada"; \
	start_studio ./build/cicada-kuda "$$tmp/main.cicada" --write; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --save-cues; \
	stop_studio; \
	start_studio ./build/cicada-kuda "$$tmp/main.cicada"; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --reopen-cues; \
	stop_studio; cmp examples/first-song/main.cicada "$$tmp/main.cicada"; \
	printf 'occupied\n' > "$$take"; \
	start_studio ./build/cicada-kuda "$$tmp/main.cicada" --write; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --conflict-takes "$$tmp/main.cicada"; \
	stop_studio; cmp examples/first-song/main.cicada "$$tmp/main.cicada"; \
	printf 'occupied\n' | cmp - "$$take"; rm "$$take"; \
	start_studio ./build/cicada-kuda "$$tmp/main.cicada" --write; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --save-takes "$$tmp/main.cicada"; \
	stop_studio; \
	start_studio ./build/cicada-kuda "$$tmp/main.cicada"; \
	"$$tmp/session" "$(STUDIO_TEST_PORT)" --reopen-takes "$$tmp/main.cicada"; \
	stop_studio; \
	./build/cicada-kuda render examples/first-song/main.cicada -o "$$tmp/seek.wav" >/dev/null; \
	for state in cold restored extended damaged; do \
		start_studio ./build/cicada-kuda examples/first-song/main.cicada --checkpoint "$$tmp/seek.dsp"; \
		if [ "$$state" = restored ] || [ "$$state" = extended ]; then grep -q 'checkpoint restored' "$$log"; \
		elif grep -q 'checkpoint restored' "$$log"; then exit 1; fi; \
		"$$tmp/session" "$(STUDIO_TEST_PORT)" --seek "$$tmp/seek.wav"; \
		if [ "$$state" = restored ]; then \
			size=$$(wc -c < "$$tmp/seek.dsp"); \
			"$$tmp/session" "$(STUDIO_TEST_PORT)" --seek-back "$$tmp/seek.wav"; \
			i=0; while [ "$$(wc -c < "$$tmp/seek.dsp")" -le "$$size" ]; do \
				if [ "$$i" -ge 100 ]; then cat "$$log" >&2; exit 1; fi; \
				i=$$((i+1)); sleep 0.05; \
			done; \
		elif [ "$$state" = extended ]; then \
			"$$tmp/session" "$(STUDIO_TEST_PORT)" --seek-back "$$tmp/seek.wav"; \
		elif [ "$$state" = cold ]; then \
			i=0; until grep -q 'checkpoint saved' "$$log"; do \
				if [ "$$i" -ge 100 ]; then cat "$$log" >&2; exit 1; fi; \
				i=$$((i+1)); sleep 0.05; \
			done; \
		fi; \
		stop_studio; \
		if [ "$$state" = extended ]; then printf x >> "$$tmp/seek.dsp"; fi; \
	done

SCORE ?= examples/first-song/main.cicada
bench-kuda-playback: kuda-dsp
	"$(KUDA)" run cmd/cicada-kuda/tests/playback -- "$(SCORE)"

.PHONY: test-kuda-project
test-kuda-project: build-kuda
	@set -eu; tmp=$$(mktemp -d); app="$$PWD/build/cicada-kuda"; \
	trap 'rm -f "$$tmp/first-song/main.cicada" "$$tmp/first-song/cicada.mod" "$$tmp/song.wav"; rmdir "$$tmp/first-song" "$$tmp"' EXIT; \
	"$$app" new "$$tmp/first-song" --json | grep -F '"schema":"cicada.kuda_new.v1"'; \
	if "$$app" new "$$tmp/first-song" 2>/dev/null; then exit 1; fi; \
	cmp examples/first-song/cicada.mod "$$tmp/first-song/cicada.mod"; \
	cmp examples/first-song/main.cicada "$$tmp/first-song/main.cicada"; \
	"$$app" check examples/multifile --json | grep -F '"bars":2'; \
	"$$app" check "$$tmp/first-song/cicada.mod" --json | grep -F '"tracks":3'; \
	cd "$$tmp/first-song"; \
	"$$app" parse --json >/dev/null; \
	"$$app" symbols | grep -F '21:9     definition pattern    pulse'; \
	"$$app" symbols --refs --json | grep -F '"role":"reference","kind":"pattern","name":"pulse","position":{"Line":31,"Column":10}' >/dev/null; \
	"$$app" check --json | grep -F '"frames":768000'; \
	"$$app" render -o "$$tmp/song.wav" --json | grep -F '"frames":912000'; \
	"$$app" inspect "$$tmp/song.wav" --json | grep -F '"frames":912000'; \
	"$$app" measure "$$tmp/song.wav" --lufs -24 --true-peak-max=-9 --json | grep -F '"ok":true' >/dev/null; \
	code=0; "$$app" measure --lufs -14 "$$tmp/song.wav" --json >/dev/null || code=$$?; test "$$code" = 1; \
	code=0; "$$app" measure --mono-loss-max=-1 "$$tmp/song.wav" >/dev/null 2>&1 || code=$$?; test "$$code" = 2

.PHONY: test-kuda-fmt
test-kuda-fmt: build-kuda
	@set -eu; tmp=$$(mktemp -d); app="$$PWD/build/cicada-kuda"; \
	trap 'rm -f "$$tmp/cicada.mod" "$$tmp/main.cicada" "$$tmp/part.cicada" "$$tmp/before" "$$tmp/after"; rmdir "$$tmp"' EXIT; \
	"$$app" fmt examples/first-song | cmp examples/first-song/main.cicada -; \
	"$$app" fmt examples/multifile --json | grep -F '"files":3'; \
	cd "$$tmp"; \
	printf '%s\n' 'entry "main.cicada"' 'source "main.cicada"' 'source "part.cicada"' > cicada.mod; \
	printf 'tempo    120\n' > main.cicada; cp main.cicada before; \
	printf 'track unfinished {\n' > part.cicada; \
	if "$$app" fmt -w 2>/dev/null; then exit 1; fi; cmp before main.cicada; \
	printf 'track  t  drums {}\n' > part.cicada; \
	code=0; "$$app" fmt --check || code=$$?; test "$$code" = 1; cmp before main.cicada; \
	"$$app" fmt main.cicada > after; cmp before main.cicada; \
	"$$app" fmt -w cicada.mod --json | grep -F '"files":2,"changed":2,"written":2'; \
	cmp after main.cicada; printf 'tempo 120\n' | cmp main.cicada -; \
	"$$app" fmt --check --json | grep -F '"files":2,"changed":0,"written":0'; \
	code=0; "$$app" fmt --check -w 2>/dev/null || code=$$?; test "$$code" = 2

test-kuda: build-kuda test-kuda-project test-kuda-fmt
ifeq ($(KUDA_TARGET),native)
	"$(KUDA)" check $(KUDA_ASSET) cmd/cicada-kuda
	"$(KUDA)" verify $(KUDA_ASSET) cmd/cicada-kuda
	"$(KUDA)" run scripts/test_cicada_cli.kd
endif
	"$(KUDA)" lint --strict cmd/cicada-kuda
	"$(KUDA)" run cmd/cicada-kuda/tests/wav
	"$(KUDA)" run cmd/cicada-kuda/tests/recording
	@set -eu; tmp=$$(mktemp -d); \
	trap 'rm -f "$$tmp/manifest.json" "$$tmp/pulse.wav.gz"; rmdir "$$tmp"' EXIT; \
	"$(KUDA)" run cmd/cicada-kuda/tests/bank -- --pulse "$$tmp/manifest.json" "$$tmp/pulse.wav.gz"
	"$(KUDA)" run cmd/cicada-kuda/tests/clip
	"$(KUDA)" run cmd/cicada-kuda/tests/server
	"$(KUDA)" run cmd/cicada-kuda/tests/editor
	"$(KUDA)" run cmd/cicada-kuda/tests/takes
	"$(KUDA)" run cmd/cicada-kuda/tests/takeaudio
	"$(KUDA)" run cmd/cicada-kuda/tests/gain
	"$(KUDA)" run cmd/cicada-kuda/tests/mix_lanes
	"$(KUDA)" run cmd/cicada-kuda/tests/cue
	"$(KUDA)" run cmd/cicada-kuda/tests/mixer
	"$(KUDA)" run cmd/cicada-kuda/tests/format
	"$(KUDA)" run cmd/cicada-kuda/tests/symbols
	"$(KUDA)" run cmd/cicada-kuda/tests/loudness
	"$(KUDA)" run cmd/cicada-kuda/tests/measure
	"$(KUDA)" run cmd/cicada-kuda/tests/playback
	"$(KUDA)" run cmd/cicada-kuda/tests/score
	"$(KUDA)" run cmd/cicada-kuda/tests/schedule
	"$(KUDA)" run cmd/cicada-kuda/tests/drums
	"$(KUDA)" run cmd/cicada-kuda/tests/drums_kit
	"$(KUDA)" run cmd/cicada-kuda/tests/keys
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_extra
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_modal
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_patch
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_texture
	"$(KUDA)" run cmd/cicada-kuda/tests/keys_guitar
	"$(KUDA)" run cmd/cicada-kuda/tests/sampler
	"$(KUDA)" run cmd/cicada-kuda/tests/battery
	"$(KUDA)" run cmd/cicada-kuda/tests/neural
	"$(KUDA)" run cmd/cicada-kuda/tests/analog
	"$(KUDA)" run cmd/cicada-kuda/tests/pluck
	"$(KUDA)" run cmd/cicada-kuda/tests/band
	"$(KUDA)" run cmd/cicada-kuda/tests/solo
	"$(KUDA)" run cmd/cicada-kuda/tests/wind
	"$(KUDA)" run cmd/cicada-kuda/tests/perc
	"$(KUDA)" run cmd/cicada-kuda/tests/acid
	"$(KUDA)" run cmd/cicada-kuda/tests/strip
	"$(KUDA)" run cmd/cicada-kuda/tests/engine
	./build/cicada-kuda check examples/first-song/main.cicada --json
	./build/cicada-kuda check examples/std-synth/main.cicada --json
	./build/cicada-kuda check examples/libraries/lib/demo/tone/tone.cicada --json
	@set -eu; tmp=$$(mktemp -d); \
	trap 'rm -f "$$tmp/entry.wav" "$$tmp/part.wav" "$$tmp/cicada.sum" "$$tmp/cicada.mod" "$$tmp/main.cicada"; rmdir "$$tmp"' EXIT; \
	./build/cicada-kuda render examples/multifile/main.cicada -o "$$tmp/entry.wav"; \
	./build/cicada-kuda render examples/multifile/parts/voices.cicada -o "$$tmp/part.wav"; \
	cmp "$$tmp/entry.wav" "$$tmp/part.wav"; \
	cp examples/std-synth/main.cicada examples/std-synth/cicada.mod "$$tmp/"; \
	if ./build/cicada-kuda check "$$tmp/main.cicada" --json; then exit 1; fi; \
	cp examples/std-synth/cicada.sum "$$tmp/cicada.sum"; \
	./build/cicada-kuda check "$$tmp/main.cicada" --json; \
	sed 's/sha256:./sha256:f/' examples/std-synth/cicada.sum > "$$tmp/cicada.sum"; \
	if ./build/cicada-kuda check "$$tmp/main.cicada" --json; then exit 1; fi
	@set -eu; code=0; \
	message=$$(./build/cicada-kuda render examples/first-song/main.cicada --bits 20 --json) || code=$$?; \
	test "$$code" = 2; \
	test "$$message" = '{"schema":"cicada.kuda_render.v1","version":1,"error":{"code":"usage","message":"invalid command or arguments"}}'
	./build/cicada-kuda parse examples/first-song/main.cicada > /dev/null
	./build/cicada-kuda parse language/testdata/section-chain.cicada > /dev/null
	./build/cicada-kuda inspect circuit-kit.wav
	@set -eu; tmp=$$(mktemp -d); \
	trap 'rm -f "$$tmp/clip.wav"; rmdir "$$tmp"' EXIT; \
	./build/cicada-kuda render circuit-kit.wav "$$tmp/clip.wav" --start 12000 --end 300000 --reverse; \
	./build/cicada-kuda inspect "$$tmp/clip.wav" | grep -F '"frames":288000'

build-core:
	mkdir -p build
	GOFLAGS=-buildvcs=false go build -o build/cicada ./cmd/cicada

# Times an agent's loop with build/cicada on the reference scores and checks
# the speed gates in cmd/cicada-bench/gates.go; BENCH_ARGS=--enforce fails on
# a gate. The large song's render and audition cover its first 8 bars. It also
# renders a piano chord held through a reverb and the large song with every
# track off (render:held, render:silent), reported without a gate.
.PHONY: bench-agent-loop test-render-identity
BENCH_ARGS ?=
bench-agent-loop: build-core
	go run ./cmd/cicada-bench --cicada build/cicada --large-bars 8 --json build/bench-agent-loop.json $(BENCH_ARGS)

# Times and counts what one edit costs (internal/benchscore/applybench): the
# hot edits on the reference scores REF-S, REF-P and REF-L through edit.Apply
# with the edit service's options, the work of each Apply counted (build tag
# cicada_counters) and its state checked against a full compile. It reports;
# it gates nothing yet. APPLY_BENCH_ENV sets the runs, for example
# CICADA_APPLY_BENCH_LARGE_RUNS=5 (see TestApplyBenchmark). bench-apply-wasm
# runs the same in js/wasm under Node, with GOMAXPROCS unset (Go's js/wasm
# port cannot start threads), using the score engine's native limits profile.
.PHONY: bench-apply bench-apply-wasm test-apply-work
APPLY_BENCH_ENV ?=
bench-apply:
	mkdir -p build
	go test -tags cicada_counters -count=1 -run '^TestApplyBenchOptionsMatchTheService$$' ./cmd/cicada
	env CICADA_APPLY_BENCH=1 CICADA_APPLY_BENCH_OUT=$(CURDIR)/build/bench-apply.md $(APPLY_BENCH_ENV) go test -tags cicada_counters -count=1 -timeout=60m -run '^TestApplyBenchmark$$' -v ./internal/benchscore/applybench

# The work each hot edit may do, counted (build tag cicada_counters): with the
# kept state, one Apply parses the score once and validates and builds the
# engine once. make test and test-ci-core run it, so the counts cannot regress.
test-apply-work:
	go test -tags cicada_counters -count=1 -run '^TestApply(WorkPerState|BatchWork)$$' ./internal/benchscore/applybench

bench-apply-wasm:
	mkdir -p build
	env -u GOMAXPROCS GOOS=js GOARCH=wasm CICADA_APPLY_BENCH=1 CICADA_APPLY_BENCH_OUT=$(CURDIR)/build/bench-apply-wasm.md $(APPLY_BENCH_ENV) go test -exec "$$(go env GOROOT)/lib/wasm/go_js_wasm_exec" -tags 'cicada_counters cicada_native_limits' -count=1 -timeout=120m -run '^TestApplyBenchmark$$' -v ./internal/benchscore/applybench

# Renders every example score with and without the stored mix (render.MasterCache)
# and compares the bytes: plain, normalized, and at -14 and -9 LUFS.
test-render-identity:
	CICADA_RENDER_IDENTITY_SWEEP=1 go test ./cmd/cicada -run '^TestRenderCacheIdentity$$' -count=1 -timeout=110m -v

# Checks that flushing subnormal numbers (kernel/dsp/subnormal) leaves the
# 24-bit files cicada render writes unchanged: renders the WAV parity subset
# and the flush cases (cmd/cicada/testdata/flush) in a build with the tag
# cicada_noflush, where Flush returns its argument, and requires the same
# bytes as the ordinary build in every mode. FLUSH_REFERENCE names hashes the
# ordinary build already wrote (CICADA_WAV_PARITY_OUT), as CI's amd64 parity
# job does; without it the target renders them first.
.PHONY: test-flush-identity
FLUSH_REFERENCE ?=
test-flush-identity:
	mkdir -p build/flush-identity
	bash -o pipefail -c 'set -e; reference="$(FLUSH_REFERENCE)"; \
	  if [ -z "$$reference" ]; then \
	    reference="$$PWD/build/flush-identity/flush.txt"; \
	    CICADA_WAV_PARITY_OUT="$$reference" go test -timeout=20m ./cmd/cicada -run "^TestExampleWAVParity$$" -count=1; \
	  fi; \
	  CICADA_WAV_PARITY_REFERENCE="$$reference" go test -tags cicada_noflush -timeout=20m ./cmd/cicada -run "^TestExampleWAVParity$$" -count=1 -v | tee build/flush-identity/report.txt; \
	  grep -q -- "^--- PASS: TestExampleWAVParity " build/flush-identity/report.txt'

# Regenerates the committed agent front door (llms.txt, AGENTS.md's generated
# region, the quick start the binary embeds, examples/first-song/AGENTS.md),
# whose only inputs are the quick start and stable text, and builds
# llms-full.txt from the manual, which is not committed.
.PHONY: agent-front-door
agent-front-door:
	CICADA_UPDATE_AGENT_FRONT_DOOR=1 CICADA_LLMS_FULL_OUT=$(CURDIR)/llms-full.txt go test ./internal/agentguide -run '^(TestAgentFrontDoorIsCurrent|TestLLMsFullFitsItsBudget)$$' -count=1

# The two render paths (the direct mixer and the scheduled engine) must play the
# same notes and write the same float32 bytes at 44.1 kHz (TestRenderPathsAgree;
# CI job "M0 render paths agree"). The audio target compares whole songs at
# 48 kHz and only reports (nightly).
.PHONY: test-render-paths test-render-paths-audio
test-render-paths:
	go test ./render -run '^TestRenderPathsAgree$$' -count=1 -v

test-render-paths-audio:
	CICADA_PATHS_AUDIO=full go test ./render -run '^TestRenderPathsAudio$$' -count=1 -timeout=60m -v

# The agent task suite (internal/agentsuite) drives build/cicada through one
# scripted task that reads only JSON: help, intents, symbols, check, apply,
# render to a loudness target and audition. It must finish within 2 minutes.
# It starts by following the quick start that cicada agents prints, and runs the
# examples of docs/manual/agents.md and docs/manual/agent-quickstart.md too.
.PHONY: test-agent-surface
test-agent-surface: build-core
	CICADA_BIN=$(CURDIR)/build/cicada CICADA_AGENT_SUITE=1 go test ./internal/agentsuite -run '^(TestAgentTaskSuite|TestAgentBrighterBassTask|TestAgentDocumentationExamples)$$' -count=1 -v

# The GoSX app has its own Go 1.26 module; the realtime TinyGo core stays 1.25.
build-workstation:
	cd workstation && go run -mod=mod m31labs.dev/gosx/cmd/gosx build .
	mkdir -p build/workstation
	cp workstation/dist/server/app build/cicada-workstation.new
	mv -f build/cicada-workstation.new build/cicada-workstation
	cp workstation/dist/build.json build/workstation/build.json
	rm -rf build/workstation/assets build/workstation/public
	cp -R workstation/dist/assets workstation/dist/public build/workstation/

build-workstation-release:
	cd workstation && go run -mod=mod m31labs.dev/gosx/cmd/gosx build --prod .
	mkdir -p build/workstation
	cp workstation/dist/server/app build/cicada-workstation.new
	mv -f build/cicada-workstation.new build/cicada-workstation
	cp workstation/dist/build.json build/workstation/build.json
	rm -rf build/workstation/assets build/workstation/public
	cp -R workstation/dist/assets workstation/dist/public build/workstation/

test-workstation:
	cd workstation && go generate ./... && go test -race ./... -count=1

.PHONY: engine-size-report
# What fills the UI engine WebAssembly, by section, runtime table, package and
# module, with the linker's reason for each large package and two floor
# programs. Writes workstation/build/engine-size.json; see workstation/README.md.
ENGINE_SIZE_ARGS ?=
engine-size-report:
	cd workstation && go run ./internal/enginesize -o build/engine-size.json $(ENGINE_SIZE_ARGS)

.PHONY: test-collaboration
test-collaboration:
	cd workstation && GOWORK=off go test -race ./collab ./ -run 'Test(Concurrent|Undo|Transactional|SeededOffline|Collaboration)' -count=1 -v

.PHONY: test-studio-continuity
# Requires a running Studio with the marked disposable browser-test score.
test-studio-continuity:
	node --test workstation/browser/continuity.test.cts

.PHONY: test-studio-latency
# Requires a fresh Studio (the benchmark claims its one-use owner session) on a
# disposable fixture from continuity.test.cts or placements.test.cjs, with
# CICADA_STUDIO_URL and CICADA_STUDIO_STARTUP_LOG set. Report mode by default;
# CICADA_BENCH_GATES=enforce fails on a missed gate. Also reads
# CICADA_BENCH_VIEWPORT, CICADA_BENCH_PLAYBACK, CICADA_BENCH_WARMUPS and CICADA_BENCH_TRIALS.
CICADA_BENCH_REPORT ?= build/studio-latency.json
export CICADA_BENCH_REPORT
test-studio-latency:
	mkdir -p $(dir $(CICADA_BENCH_REPORT))
	CICADA_BENCH_GATES=$${CICADA_BENCH_GATES:-report} node workstation/browser/edit-undo-benchmark.cts > /dev/null

.PHONY: test-studio-modulation-source
# Requires a fresh Studio process, disposable score, and proof directory.
test-studio-modulation-source:
	node --test workstation/browser/modulation-source.test.cjs

.PHONY: test-studio-add-insert
# Requires a fresh Studio process and disposable score.
test-studio-add-insert:
	node --test workstation/browser/add-insert.test.cts

.PHONY: test-studio-chorus
# Requires a fresh Studio process, disposable score, and proof directory.
test-studio-chorus:
	node --test workstation/browser/chorus.test.cjs

.PHONY: test-studio-pattern-machine
# Requires a fresh Studio process, disposable score, and proof directory.
test-studio-pattern-machine:
	node --test workstation/browser/pattern-machine.test.cjs

.PHONY: test-studio-shell
# Requires a fresh Studio process with a disposable score; this suite edits the score.
test-studio-shell:
	node --test workstation/browser/shell.test.cts

.PHONY: test-studio-mixer-strips
# Requires a fresh Studio process with a disposable score; this suite mutes and unmutes a track.
test-studio-mixer-strips:
	node --test workstation/browser/mixer-strips.test.cjs

.PHONY: test-studio-edits
# Requires a fresh Studio process with a disposable continuity score; this suite
# draws notes, undoes and redoes, and refuses a stale write.
test-studio-edits:
	node --test workstation/browser/studio-edits.test.cts

.PHONY: test-studio-notes
# Requires a fresh Studio process on note-editor.test.cjs --write-fixture; this suite quantizes and undoes.
test-studio-notes:
	node --test workstation/browser/note-editor.test.cjs

.PHONY: test-studio-columns
# Requires a fresh Studio process and an absolute CICADA_COLUMN_PROOF_DIR.
test-studio-columns:
	node --test workstation/browser/columns.test.cjs

.PHONY: test-studio-first-song
# Requires an untouched disposable first-light project and CICADA_SONG_PROOF_DIR.
test-studio-first-song:
	node --test workstation/browser/first-song.test.cjs

.PHONY: test-studio-export-sources
# Requires a disposable examples/studio-project copy and CICADA_EXPORT_PROOF_DIR.
test-studio-export-sources:
	node --test workstation/browser/export-sources.test.cjs

.PHONY: test-studio-export-stems
# Requires a disposable examples/studio-project copy and CICADA_STEMS_PROOF_DIR.
test-studio-export-stems:
	node --test workstation/browser/export-stems.test.cjs

.PHONY: test-studio-portable-song
# Requires a generated portable-song fixture and CICADA_PORTABLE_PROOF_DIR.
test-studio-portable-song:
	node --test workstation/browser/portable-song.test.cjs

.PHONY: test-studio-code-recovery
# Requires a disposable studio-project copy; restart it for each recovery phase.
test-studio-code-recovery:
	node --test workstation/browser/code-recovery.test.cjs

.PHONY: test-studio-placements
test-studio-placements:
	node --test workstation/browser/placements.test.cjs

.PHONY: test-studio-collaboration
test-studio-collaboration:
	node --test workstation/browser/collaboration.test.cts

.PHONY: test-studio-dock-fit
# Requires a fresh Studio on a continuity.test.cts fixture and an absolute CICADA_DOCK_PROOF_DIR.
test-studio-dock-fit:
	node --test workstation/browser/dock-fit.test.cjs

.PHONY: test-studio-meter-performance
# Requires a fresh Studio and CICADA_METERS_URL; it checks for no repaint of unchanged meters and for a poll gap of at most 100 ms (page clock).
test-studio-meter-performance:
	node --test workstation/browser/meter-performance.test.cjs

.PHONY: test-studio-recording-setup
# Requires a fresh Studio on recording-setup.test.cjs --write-fixture, CICADA_SETUP_URL and CICADA_VOCAL_PROOF_DIR.
test-studio-recording-setup:
	node --test workstation/browser/recording-setup.test.cjs

.PHONY: test-studio-recording-levels
# Requires a fresh Studio on recording-levels.test.cjs --write-fixture, CICADA_LEVELS_URL and CICADA_LEVELS_PROOF_DIR.
test-studio-recording-levels:
	node --test workstation/browser/recording-levels.test.cjs

.PHONY: test-studio-vocals
# Requires a fresh Studio on the print-sources fixture (--primary-arrangement) and CICADA_VOCAL_PROOF_DIR.
test-studio-vocals:
	node --test workstation/browser/vocals.test.cjs

.PHONY: test-studio-vocal-levels
# Requires a fresh Studio on the print-sources fixture, CICADA_LEVELING_URL, CICADA_LEVELING_SCORE and CICADA_LEVELING_PROOF_DIR.
test-studio-vocal-levels:
	node --test workstation/browser/vocal-levels.test.cjs

.PHONY: test-studio-shared-capture
# Requires a fresh Studio on a continuity.test.cts fixture and CICADA_SHARED_CAPTURE_PROOF_DIR;
# run it once for MPE and once with CICADA_CAPTURE_KIND=channel, each on a fresh Studio.
test-studio-shared-capture:
	node --test workstation/browser/shared-capture.test.cjs

.PHONY: test-studio-performance
# Requires a fresh Studio on performance.test.cjs --write-fixture and CICADA_PERFORMANCE_PROOF_DIR.
# Run once with CICADA_PERFORMANCE_PART=capacity (CICADA_CAPACITY_URL) and once with =buffer (CICADA_BUFFER_URL), each on a fresh Studio.
test-studio-performance:
	node --test workstation/browser/performance.test.cjs

.PHONY: test-studio-scene-launch-keys
# Requires a fresh Studio on a continuity.test.cts fixture.
test-studio-scene-launch-keys:
	node --test workstation/browser/scene-launch-keys.test.cjs

.PHONY: test-studio-live-write
# Requires Studio with a synthetic microphone: build the harness (go test -c ./cmd/cicada), start
# TestSyntheticStudioUIHarness on live-fixture.cjs --no-curve, and put cicada-workstation in front of it.
# Set CICADA_LIVE_WRITE_SCORE and CICADA_LIVE_WRITE_PROOF_DIR. scripts/ci-studio-browser.sh live_write shows how.
test-studio-live-write:
	node --test workstation/browser/live-write.test.cjs

.PHONY: test-studio-live-write-uncertain
# As test-studio-live-write, on a fresh Studio per CICADA_LIVE_WRITE_FAILURE (reject, lost, timeout, late).
test-studio-live-write-uncertain:
	node --test workstation/browser/live-write-uncertain.test.cjs

.PHONY: test-studio-amp-automation
# Requires a fresh Studio on amp-automation.test.cjs --write-fixture DIR (score DIR/main.cicada).
# Set CICADA_AMP_AUTOMATION_FIXTURE to that score and CICADA_AMP_AUTOMATION_PROOF_DIR.
test-studio-amp-automation:
	node --test workstation/browser/amp-automation.test.cjs

test-kernel:
	go test ./kernel/... -count=1

test-alloc:
	go test ./kernel/... -run 'Test.*(Allocate|Allocs|AllocationFree)' -count=1 -v

test-timing:
	go test ./kernel/seq ./kernel/engine -run 'Test.*(Clock|Timing|Tick|Tempo|Quantize|Gate|Slide|Chain|Mask|Block|Swing|Ratchet|Tie|Probability|Restart|Scene)' -count=1 -v
	CICADA_WALLCLOCK_TIMING=1 go test ./kernel/amp -run '^TestAmpP99BlockBudget$$' -count=1 -v

test-golden:
	go run ./cmd/cicada golden

# Renders every example score with --jobs 1 and with 2, 4, 8 and the automatic
# job count, plain and at -14 LUFS, and compares the bytes (render lanes).
.PHONY: test-parallel-identity
test-parallel-identity:
	CICADA_PARALLEL_IDENTITY_SWEEP=1 go test ./cmd/cicada -run '^TestParallelRenderIdentity$$' -count=1 -timeout=110m -v

# Runs the render lanes under the race detector with the lanestress hook. At
# each hand-off point of the lane protocol the hook sleeps 1 ms (five times a
# lane's spin window) at about 1 in 32 hand-offs and yields at about 1 in 4 of
# the rest, chosen by a hash of the seed and the hand-off (site, segment,
# lane, chunk), with no state shared between goroutines. Each test binary
# prints its seed; CICADA_LANE_STRESS_SEED=<seed> gives every hand-off the same
# delay again. It runs the forced-lane tests and the identity subset with every
# segment on every lane, once per GOMAXPROCS value in LANE_STRESS_PROCS ("all"
# is every CPU), so the job counts 4 and 8 exceed the processors.
# LANE_STRESS_COUNT repeats the quick sets (renderlanes, render) and
# LANE_STRESS_HEAVY_COUNT the slow ones (the engine tests, the identity subset).
# The nightly CI job runs 10 and 10 at 2, 3 and all; pull requests that touch
# the lanes run LANE_STRESS_PROCS=2 LANE_STRESS_COUNT=3 LANE_STRESS_HEAVY_COUNT=1.
LANE_STRESS_PROCS ?= 2 3 all
LANE_STRESS_COUNT ?= 10
LANE_STRESS_HEAVY_COUNT ?= 10
.PHONY: test-lane-stress
test-lane-stress:
	@set -e; for procs in $(LANE_STRESS_PROCS); do \
		if [ "$$procs" = all ]; then run="env -u GOMAXPROCS"; else run="env GOMAXPROCS=$$procs"; fi; \
		echo "== lane stress: GOMAXPROCS $$procs, -count=$(LANE_STRESS_COUNT), heavy -count=$(LANE_STRESS_HEAVY_COUNT)"; \
		$$run go test -race -tags lanestress ./internal/renderlanes -run '^Test(RunRendersEveryTrackOnce|LightSegmentsStaySerial|PanicInALaneReachesTheCaller|PanicInTheCallersLane|BudgetLimitsConcurrentPools|LaneCountChangesBetweenSegments|ForcedLanesRenderEachSegmentOnce)$$' -count=$(LANE_STRESS_COUNT) -timeout=30m -v; \
		$$run go test -race -tags lanestress ./render -run '^Test(DirectLanes|AudioClipLanes)' -count=$(LANE_STRESS_COUNT) -timeout=30m -v; \
		$$run go test -race -tags lanestress ./kernel/engine -run '^TestOfflineParallel' -count=$(LANE_STRESS_HEAVY_COUNT) -timeout=60m -v; \
		$$run CICADA_PARALLEL_IDENTITY_STRESS=1 go test -race -tags lanestress ./cmd/cicada -run '^TestParallelRenderIdentity$$' -count=$(LANE_STRESS_HEAVY_COUNT) -timeout=100m -v; \
	done

test-midi-virtual: build-core
	GOWORK=off PULSE_SERVER=unix:/nonexistent node ./cmd/cicada/test-midi-virtual.cjs

.PHONY: test-mpe-virtual
test-mpe-virtual: build
	GOWORK=off PULSE_SERVER=unix:/nonexistent node ./cmd/cicada/test-mpe-virtual.cjs

# This builds only the sequencer probe, not the eventual audio kernel.
probe-wasm:
	mkdir -p build
	GOFLAGS=-buildvcs=false tinygo build -target=wasm-unknown -opt=2 -panic=trap -no-debug -o build/cicada-seq.wasm ./cmd/cicada-seq-wasm

# Give frequently called functions smaller indices after the final folding pass.
build-kernel-wasm:
	mkdir -p build
	@python3 scripts/run-with-timeout.py --kill-after=5s $(KERNEL_WASM_BUILD_TIMEOUT) env GOFLAGS=-buildvcs=false GOTOOLCHAIN=$(KERNEL_WASM_GO_VERSION) sh -c '\
		tinygo version && sh scripts/wasm-opt.sh --version && \
		tinygo build -tags cicada_reactor -target=wasm-unknown $(if $(KERNEL_WASM_LLVM_FEATURES),-llvm-features=$(KERNEL_WASM_LLVM_FEATURES)) -opt=$(KERNEL_WASM_OPT) -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-kernel.wasm ./cmd/cicada-kernel-wasm && \
		sh scripts/wasm-opt.sh $(KERNEL_WASM_BINARYEN_FLAGS) build/cicada-kernel.wasm -o build/cicada-kernel.optimized.wasm && \
		sh scripts/wasm-opt.sh --enable-bulk-memory --enable-nontrapping-float-to-int $(if $(findstring +simd128,$(KERNEL_WASM_LLVM_FEATURES)),--enable-simd) --code-folding -Oz --converge build/cicada-kernel.optimized.wasm -o build/cicada-kernel.folded.wasm && \
		sh scripts/wasm-opt.sh --enable-bulk-memory --enable-nontrapping-float-to-int $(if $(findstring +simd128,$(KERNEL_WASM_LLVM_FEATURES)),--enable-simd) --simplify-locals --code-folding -Oz --converge build/cicada-kernel.folded.wasm -o build/cicada-kernel.optimized.wasm && \
		sh scripts/wasm-opt.sh --enable-bulk-memory --enable-nontrapping-float-to-int $(if $(findstring +simd128,$(KERNEL_WASM_LLVM_FEATURES)),--enable-simd) --reorder-functions build/cicada-kernel.optimized.wasm -o build/cicada-kernel.wasm' || { \
		status=$$?; \
		if [ $$status -eq 124 ] || [ $$status -eq 137 ]; then \
			echo "FAIL build-kernel-wasm: TinyGo kernel build exceeded $(KERNEL_WASM_BUILD_TIMEOUT) budget" >&2; \
		fi; \
		exit $$status; \
	}
	go run ./cmd/cicada-wasm-size build/cicada-kernel.wasm

# Band kernel: the core kernel plus 128 voices, track effects, sampler chords, kit
# lanes bound to sample packs and a sample bank the host fills before init.
# Game scores of a marching band need it (cicada check --profile browser).
build-band-wasm:
	mkdir -p build
	GOWORK=off GOFLAGS=-buildvcs=false tinygo build -tags band,trackfx,cicada_reactor -target=wasm-unknown $(if $(KERNEL_WASM_LLVM_FEATURES),-llvm-features=$(KERNEL_WASM_LLVM_FEATURES)) -opt=$(KERNEL_WASM_OPT) -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-band.wasm ./cmd/cicada-kernel-wasm
	sh scripts/wasm-opt.sh $(KERNEL_WASM_BINARYEN_FLAGS) build/cicada-band.wasm -o build/cicada-band.optimized.wasm
	sh scripts/wasm-opt.sh --enable-bulk-memory --enable-nontrapping-float-to-int $(if $(findstring +simd128,$(KERNEL_WASM_LLVM_FEATURES)),--enable-simd) --code-folding -Oz --converge build/cicada-band.optimized.wasm -o build/cicada-band.wasm
	rm -f build/cicada-band.optimized.wasm
	go run ./cmd/cicada-wasm-size --report-only build/cicada-band.wasm

# Optional full track-processing core. Automatically selected by project images;
# its added bytes are reported separately from the default kernel budget.
build-vocals-wasm:
	mkdir -p build
	@python3 scripts/run-with-timeout.py --kill-after=5s $(KERNEL_WASM_BUILD_TIMEOUT) env GOFLAGS=-buildvcs=false sh -c '\
		tinygo build -tags trackfx,cicada_reactor -target=wasm-unknown $(if $(KERNEL_WASM_LLVM_FEATURES),-llvm-features=$(KERNEL_WASM_LLVM_FEATURES)) -opt=$(KERNEL_WASM_OPT) -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-vocals.wasm ./cmd/cicada-kernel-wasm && \
		sh scripts/wasm-opt.sh -Oz build/cicada-vocals.wasm -o build/cicada-vocals.optimized.wasm && \
		mv build/cicada-vocals.optimized.wasm build/cicada-vocals.wasm'
	go run ./cmd/cicada-wasm-size --report-only build/cicada-vocals.wasm

# Optional modulator module: the vocals module's tags plus the detail layer
# (spec 24). Images with header flag bit 1 need it; the default core refuses them.
build-modular-wasm:
	mkdir -p build
	@python3 scripts/run-with-timeout.py --kill-after=5s $(KERNEL_WASM_BUILD_TIMEOUT) env GOFLAGS=-buildvcs=false sh -c '\
		tinygo build -tags modular,trackfx,cicada_reactor -target=wasm-unknown $(if $(KERNEL_WASM_LLVM_FEATURES),-llvm-features=$(KERNEL_WASM_LLVM_FEATURES)) -opt=$(KERNEL_WASM_OPT) -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-modular.wasm ./cmd/cicada-kernel-wasm && \
		sh scripts/wasm-opt.sh -Oz build/cicada-modular.wasm -o build/cicada-modular.optimized.wasm && \
		mv build/cicada-modular.optimized.wasm build/cicada-modular.wasm'
	go run ./cmd/cicada-wasm-size --report-only build/cicada-modular.wasm

# Modulated scores that also contain keyboard voices need both optional sets.
build-keys-modular-wasm:
	mkdir -p build
	@python3 scripts/run-with-timeout.py --kill-after=5s $(KERNEL_WASM_BUILD_TIMEOUT) env GOFLAGS=-buildvcs=false GOTOOLCHAIN=$(KERNEL_WASM_GO_VERSION) sh -c '\
		tinygo build -tags keys,modular,trackfx,cicada_reactor -target=wasm-unknown $(if $(KERNEL_WASM_LLVM_FEATURES),-llvm-features=$(KERNEL_WASM_LLVM_FEATURES)) -opt=$(KERNEL_WASM_OPT) -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-keys-modular.wasm ./cmd/cicada-kernel-wasm && \
		sh scripts/wasm-opt.sh -Oz build/cicada-keys-modular.wasm -o build/cicada-keys-modular.optimized.wasm && \
		mv build/cicada-keys-modular.optimized.wasm build/cicada-keys-modular.wasm'
	go run ./cmd/cicada-wasm-size --keys-modular build/cicada-keys-modular.wasm

build-loudness-wasm:
	mkdir -p build
	GOWORK=off GOFLAGS=-buildvcs=false tinygo build -target=wasm-unknown -opt=2 -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-loudness.wasm ./cmd/cicada-loudness-wasm

# Optional keyboard module; same ABI and AudioWorklet, loaded only for keys.
build-keys-wasm:
	mkdir -p build
	GOWORK=off GOFLAGS=-buildvcs=false tinygo build -p=2 -tags 'keys trackfx cicada_reactor' -target=wasm-unknown $(if $(KERNEL_WASM_LLVM_FEATURES),-llvm-features=$(KERNEL_WASM_LLVM_FEATURES)) -opt=z -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-keys.wasm ./cmd/cicada-kernel-wasm
	sh scripts/wasm-opt.sh -Oz build/cicada-keys.wasm -o build/cicada-keys.optimized.wasm
	mv build/cicada-keys.optimized.wasm build/cicada-keys.wasm
	go run ./cmd/cicada-wasm-size --report-only build/cicada-keys.wasm
	wc -c build/cicada-keys.wasm
	test $$(wc -c < build/cicada-keys.wasm) -le 524288

test-keys-wasm: build-kernel-wasm build-keys-wasm
	CICADA_KEYS_CORE_WASM=$(CURDIR)/build/cicada-kernel.wasm GOWORK=off go test -p=2 -tags keys_wasm ./host/kernelimage -run '^TestKeysCoreWASM' -count=1 -v
	CICADA_WASM_PATH=$(CURDIR)/build/cicada-keys.wasm GOWORK=off go test -p=2 -timeout=20m -tags 'wasm_integration keys' ./cmd/cicada-kernel-wasm -run '^TestAudioWASMKeys' -count=1 -v

test-kernel-wasm: build-kernel-wasm build-vocals-wasm build-loudness-wasm
	CICADA_CHORD_WASM_PATH=$(CURDIR)/build/cicada-kernel.wasm go test -timeout=3m -tags chord_wasm ./cmd/cicada-kernel-wasm -count=1
	go test -timeout=20m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestAudioWASM' -count=1
	go test -timeout=3m -tags stream_wasm ./kernel/stream -run '^TestStreamNativeWASMParity$$' -count=1 -v
	go test -timeout=3m -tags modulate_wasm ./kernel/modulate -run '^TestModulateNativeWASMParity$$' -count=1 -v

# The kernel WASM is compiled by TinyGo (LLVM), not by the Go compiler. This
# runs the deterministic-math and processor digests compiled by TinyGo for
# WebAssembly (under Node), so a TinyGo code-generation difference fails here as
# it would on arm64 or with GOAMD64=v3. go test exits 0 when -run matches
# nothing, so every digest must print a PASS line.
TINYGO_DIGEST_PACKAGES = ./kernel/dsp/detmath ./kernel/fx ./kernel/fx/ampcab ./kernel/fx/chorus ./kernel/fx/convolution ./kernel/fx/tape ./kernel/fx/pro ./kernel/mix ./kernel/loudness ./kernel/voice/acid
TINYGO_DIGEST_TESTS = TestIdentityDigest TestSinPiDigest TestAtanDigest TestTanh32Digest TestLog1pDigest TestNearDigest TestFilterCoefficientDigest TestExp2F32Digest \
	TestCompressorDigest TestDeesserDigest TestDelayDigest TestDriveDigest TestReverbDigest TestAmpcabDigest TestAmpcabOutputDigest TestChorusDigest \
	TestConvolutionDigest TestTapeDigest TestLimiterDigest TestTransientDigest TestWidthDigest TestWidthMonoGuardDigest TestRoomDigest TestChainDigest TestNormalizeDigest \
	TestEQDigestIsIdenticalOnEveryTarget TestMixDigest TestMeterDigestIsIdenticalOnEveryTarget TestAcidDigest
test-tinygo-digests:
	mkdir -p build
	bash -o pipefail -c 'GOWORK=off GOFLAGS=-buildvcs=false tinygo test -target=wasm -v -run Digest $(TINYGO_DIGEST_PACKAGES) | tee build/tinygo-digests.txt'
	@missing=0; for name in $(TINYGO_DIGEST_TESTS); do grep -q -- "^--- PASS: $$name " build/tinygo-digests.txt || { echo "No PASS line for $$name under TinyGo" >&2; missing=1; }; done; exit $$missing

test-chord-wasm: build-kernel-wasm test-worklet-negotiation
	node host/web/chord_capability_test.cjs
	bash -o pipefail -c 'CICADA_CHORD_WASM_PATH="$(CURDIR)/build/cicada-kernel.wasm" go test -timeout=2m -tags chord_wasm ./cmd/cicada-kernel-wasm -run "^TestChordWASM" -count=1 -v | tee build/chord-wasm-report.txt build/test-chord-wasm.log'

test-parity: build-kernel-wasm build-modular-wasm build-keys-modular-wasm
	mkdir -p build/parity
	bash -o pipefail -c 'CICADA_MODULAR_WASM_PATH="$$PWD/build/cicada-modular.wasm" CICADA_PARITY_DIR="$$PWD/build/parity" go test -timeout=20m -tags wasm_integration ./cmd/cicada-kernel-wasm -run "^TestExamplesPCM24Parity$$" -count=1 -v | tee build/parity/report.txt'
	CICADA_MODULAR_WASM_PATH="$$PWD/build/cicada-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestMappedMacroNativeWASMParity$$' -count=1 -v
	CICADA_MODULAR_WASM_PATH="$$PWD/build/cicada-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestInstrumentVibratoNativeWASMParity$$' -count=1 -v
	CICADA_MODULAR_WASM_PATH="$$PWD/build/cicada-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestChorus(NativeWASMParity|InstrumentModulatorNativeWASMParity|GraphLFONativeWASMParity)$$' -count=1 -v
	CICADA_WASM_PATH="$$PWD/build/cicada-kernel.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestChorusRejectedByCoreKernel$$' -count=1 -v
	CICADA_MODULAR_WASM_PATH="$$PWD/build/cicada-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestEchoHighpassRejectedByPortableKernel$$' -count=1 -v
	CICADA_WASM_PATH="$$PWD/build/cicada-kernel.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestOscillatorBankReuseWASM$$' -count=1 -v
	CICADA_KEYS_MODULAR_WASM_PATH="$$PWD/build/cicada-keys-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestKeysChorusNativeWASMParity$$' -count=1 -v
	CICADA_WASM_PATH="$$PWD/build/cicada-kernel.wasm" CICADA_MODULAR_WASM_PATH="$$PWD/build/cicada-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestInstrumentModulatorNativeWASMParity$$' -count=1 -v
	CICADA_WASM_PATH="$$PWD/build/cicada-kernel.wasm" CICADA_MODULAR_WASM_PATH="$$PWD/build/cicada-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestGraphLFONativeWASMParity$$' -count=1 -v
	CICADA_KEYS_MODULAR_WASM_PATH="$$PWD/build/cicada-keys-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestGraphLFOKeysNativeWASMParity$$' -count=1 -v
	CICADA_MODULAR_WASM_PATH="$$PWD/build/cicada-modular.wasm" go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestSamplerExpressionNativeWASMParity$$' -count=1 -v
	CICADA_KEYS_MODULAR_WASM_PATH="$$PWD/build/cicada-keys-modular.wasm" go test -timeout=20m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestKeysModularWASMParity$$' -count=1 -v

test-loudness: build-loudness-wasm
	GOWORK=off go test ./kernel/loudness -count=1 -v

# CI splits the audio WASM tests in two jobs by overriding the next three
# variables: one job skips the one-hour memory test and the other runs only it.
# With no override, make test-wasm runs every TestAudioWASM test as before.
TEST_WASM_RUN ?= ^TestAudioWASM
TEST_WASM_SKIP ?=
TEST_WASM_LOG ?= build/test-wasm.log

test-wasm: build-kernel-wasm build-vocals-wasm test-chord-wasm test-wasm-audio

.PHONY: test-wasm-audio
test-wasm-audio: build-kernel-wasm build-vocals-wasm
	mkdir -p build
	bash -o pipefail -c "GOWORK=off nice -n 10 go test -timeout=20m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '$(TEST_WASM_RUN)' $(if $(TEST_WASM_SKIP),-skip '$(TEST_WASM_SKIP)') -count=1 -v | tee $(TEST_WASM_LOG)"

# Required unified image and opcode negotiation gates use the freshly built reactor.
test-worklet-negotiation: build-worklets
	node host/web/chord_capability_test.cjs
	node host/web/client_capability_test.cjs
	node --test host/web/worklet-followups.test.cjs host/web/client-lifecycle.test.cjs host/web/message-drain.test.cjs host/web/keys_client.test.cjs

test-browser: build-kernel-wasm build-modular-wasm
	mkdir -p build
	bash cmd/cicada/browser-runner.sh browser '^TestBrowser(Parity|SpatialParity|RenderSizeHint|StudioFlow|CaptureTargets|CaptureFault|ProcessorAllocations|StepEditQueueRegression|DraftConflict|UnifiedMixedParity|ChordGridIntegration|StudioLibrary|StudioLibraryProcessorAllocations|TripletTakePreviewAndCommit|ScoreRecordQuantizationPreviewAndCommit|ContinuousAutomationLanes|InstrumentRecording|MasterChain)$$' 5m build/test-browser.log
	bash cmd/cicada/browser-runner.sh browser,worklet_testhooks '^TestBrowserUnderrunDetector$$' 2m build/test-worklet-stall.log

# E1 measurement suite: renders every voice family and effect, writes
# build/engine-measurements.json (override with CICADA_ENGINE_MEASUREMENTS),
# and fails when a gated metric is worse than kernel/measure/testdata/tolerances.json.
# Takes about 2 seconds. See kernel/measure/README.md.
test-engine-measurements:
	mkdir -p build
	go test -p 1 -count=1 -timeout=5m -v ./kernel/measure

budget-size: build-kernel-wasm
	bash -o pipefail -c "go run ./cmd/cicada-wasm-size build/cicada-kernel.wasm host/web/processor.min.js | tee build/budget-size-report.txt"

budget-browser: build-kernel-wasm
	mkdir -p build
	bash -o pipefail -c "GOWORK=off nice -n 10 go test -tags browser ./cmd/cicada -run '^TestBrowserCPUReport$$' -count=1 -timeout=5m -v | tee build/budget-browser.log"

# Release gate: run this from WSL with Windows Chrome before any release that changes the kernel or
# the AudioWorklet processor, and keep build/release-cpu-report.log with the release record.
# It records the real p99 against the 0.67 ms budget that the Node fallback in CI does not gate.
release-cpu-report: build-kernel-wasm
	mkdir -p build
	CICADA_BROWSER=windows bash -o pipefail -c "GOWORK=off go test -tags browser ./cmd/cicada -run '^TestBrowserCPUReport$$' -count=1 -timeout=5m -v | tee build/release-cpu-report.log"
	grep -q 'Windows Chrome CPU budget' build/release-cpu-report.log

.PHONY: build-demo-browser test-demo-browser
build-demo-browser: build-kernel-wasm build-modular-wasm
	mkdir -p build/demo
	GOOS=js GOARCH=wasm go build -tags 'modular trackfx' -trimpath -o build/demo/demo.wasm ./cmd/cicada-demo-browser
	cp "$$(go env GOROOT)/lib/wasm/wasm_exec.js" build/demo/wasm_exec.js
	cp build/cicada-modular.wasm build/demo/kernel.wasm
	go run ./cmd/cicada-wasm-size --modular build/demo/kernel.wasm
	go build -trimpath -ldflags "-X main.revision=$$(git rev-parse HEAD)" -o build/cicada-demo ./cmd/cicada-demo

test-demo-browser: build-demo-browser
	go test -tags 'modular trackfx' ./host/demobrowser
	node scripts/demo-browser/test.cjs

test-browser-soak: export CICADA_BROWSER_SOAK := 1
test-browser-soak: build-demo-browser budget-browser
	@bash -c 'set +e; bash cmd/cicada/browser-runner.sh browser_soak "^TestBrowserSoak$$" 40m build/browser-soak.log & studio_pid=$$!; node scripts/demo-browser/test.cjs --soak & demo_pid=$$!; wait $$studio_pid; studio_status=$$?; wait $$demo_pid; demo_status=$$?; test $$studio_status -eq 0 && test $$demo_status -eq 0'

# wasm-unknown cannot scan the WebAssembly stack, so a collecting GC frees
# memory that is still in use; every TinyGo build here uses -gc=leaking.
build-phrase-wasm:
	mkdir -p build
	GOFLAGS=-buildvcs=false tinygo build -target=wasm-unknown -opt=2 -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-phrase.wasm ./cmd/cicada-phrase-wasm

test-phrase-wasm: build-phrase-wasm
	go test -tags wasm_integration ./cmd/cicada-phrase-wasm -run '^TestPhraseWASMParity$$' -count=1

# One source, two profiles: the core asset keeps its existing 5 KiB gate.
build-worklets:
	npm exec --yes --package=terser@5.39.0 -- terser host/web/processor.ts --define CICADA_CAPTURE=false --define CICADA_TEST=false --ecma 2020 -c passes=5,unsafe=true -m toplevel -o host/web/processor.min.js
	npm exec --yes --package=terser@5.39.0 -- terser host/web/processor.ts --define CICADA_CAPTURE=true --define CICADA_TEST=false --ecma 2020 -c passes=5,unsafe=true -m toplevel -o host/web/processor-capture.min.js

# Optional sample kernel: one prepared immutable instrument per instance.
# Audio packs stay external; the core kernel keeps its shared size gate.
.PHONY: build-sampler-wasm test-sampler-wasm
build-sampler-wasm:
	mkdir -p build
	@python3 scripts/run-with-timeout.py --kill-after=5s $(KERNEL_WASM_BUILD_TIMEOUT) env GOFLAGS=-buildvcs=false tinygo build -target=wasm-unknown -opt=2 -panic=trap -no-debug -gc=leaking -scheduler=none -o build/cicada-sampler.wasm ./cmd/cicada-sampler-wasm
	@test "$$(wc -c < build/cicada-sampler.wasm)" -le 65536 || { echo 'FAIL sampler kernel exceeds 64 KiB'; exit 1; }
	@wc -c build/cicada-sampler.wasm

test-sampler-wasm: build-sampler-wasm
	go test -tags wasm_integration ./cmd/cicada-sampler-wasm -count=1
	go test -tags sample_wasm ./kernel/voice/sample -run '^TestSampleNativeWASMDeterminism$$' -count=1

# GoSX hosting: the score pack and controller, and sample-exact native/worklet parity.
# GOSX_WORKLET_PROCESSOR is GoSX's game/audio/worklet/processor.js (a checkout of
# m31labs.dev/gosx, or its module cache directory).
test-gosx-worklet: build-kernel-wasm
	@test -n "$(GOSX_WORKLET_PROCESSOR)" || { echo "set GOSX_WORKLET_PROCESSOR to GoSX's game/audio/worklet/processor.js" >&2; exit 2; }
	go test ./sdk/gosxhost ./host/gamescore -count=1
	go test ./sdk/gosxhost -run TestWorkletMatchesNativeKernel -count=1 -v

# M5: SDK and layer-state parity over 64 bars across four native/WASM clients.
test-director: build-kernel-wasm
	node --test sdk/js/index.test.js
	go test ./sdk/director ./notation ./project ./kernel/cmd ./kernel/engine -run 'TestDirector' -count=1
	go test -timeout=5m -tags wasm_integration ./cmd/cicada-kernel-wasm -run '^TestAudioWASMDirectorM5$$' -count=1 -v

.PHONY: tsbuild tsbuild-check
tsbuild:
	cd tools/tsbuild && GOWORK=off go run . -root ../..

tsbuild-check:
	cd tools/tsbuild && GOWORK=off go run . -check -root ../..

.PHONY: build-vocoder-wasm build-vocoder
build-vocoder-wasm:
	mkdir -p build/vocoder
	tinygo build -target=wasm-unknown -opt=2 -panic=trap -no-debug -gc=leaking -scheduler=none -o build/vocoder/voice.wasm ./cmd/cicada-vocoder-wasm

build-vocoder: build-vocoder-wasm
	go run ./host/vocoder >build/vocoder/catalog.json
	node host/vocoder/build.mts

.PHONY: test-vocoder
test-vocoder: build-vocoder
	go test -tags wasm_integration -count=1 ./cmd/cicada-vocoder-wasm
	node --test host/vocoder/instrument.test.cts
