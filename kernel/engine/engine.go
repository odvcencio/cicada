// Package engine owns the bounded, allocation-free audio-thread state.
package engine

import (
	"math"
	"time"

	"m31labs.dev/cicada/kernel/dsp/detmath"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/tape"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/kernel/mix"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/spatial"
	"m31labs.dev/cicada/kernel/voice/acid"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/guitar"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
	"m31labs.dev/cicada/kernel/voice/piano"
	"m31labs.dev/cicada/kernel/voice/sample"
)

type Error string

func (e Error) Error() string { return string(e) }

type VoiceKind uint8

// MonoNoteOffPitchFlag opts a mono graph command into pitch-specific release.
// Unflagged note-off commands retain the historical all-notes-off behavior.
const MonoNoteOffPitchFlag uint16 = 0x100

const (
	VoiceOff VoiceKind = iota
	VoiceAcid
	VoiceDrums
	VoiceGraph
	VoicePiano
	VoiceGuitar                 // explicitly experimental physical model and amp
	VoiceModal        VoiceKind = 6
	VoiceAudio        VoiceKind = 8
	VoiceSample       VoiceKind = 9
	VoicePrepared     VoiceKind = 10
	VoiceGraphPoly    VoiceKind = 11
	VoiceKeys         VoiceKind = 12
	VoiceWavetable    VoiceKind = 13
	VoiceGranular     VoiceKind = 14
	VoiceBrassSection VoiceKind = 15
	VoiceBandChimes   VoiceKind = 16
	VoicePlucked      VoiceKind = 17
	VoiceChoir        VoiceKind = 18
	VoiceWind         VoiceKind = 19
	VoiceOrch         VoiceKind = 20
	VoiceHandPerc     VoiceKind = 21
	VoiceAnalog       VoiceKind = 22
	VoiceSolo         VoiceKind = 23
)

type KitLaneKind uint8

const (
	KitLaneOff KitLaneKind = iota
	KitLaneBuiltin
	KitLaneGraph
	KitLaneModeled
	KitLaneSampler // one note of a sample pack; lanes of one pack share its voices
	KitLaneBattery // persistent marching-battery drum (band builds only)
)

// KitLaneBinding selects one voice for a named drum source lane. Zero means
// the lane is omitted and silent. Programs are compiled before Engine.New.
type KitLaneBinding struct {
	Kind          KitLaneKind
	Recipe        drum.Lane
	Program       graph.Program
	GraphLevelDB  float64            `json:",omitempty"`
	GraphLevelSet bool               `json:",omitempty"`
	GraphPan      float64            `json:",omitempty"`
	Model         modeledkit.Profile `json:",omitempty"`
	ModelParams   modeledkit.Params  `json:",omitzero"`
	ModelLevelDB  float64            `json:",omitempty"`
	ModelPan      float64            `json:",omitempty"`
	// Sampler lanes start SampleNote of Pack. Lanes that name the same Pack
	// share one voice pool, so the pack's choke groups span them.
	Sampler       string       `json:",omitempty"`
	SampleNote    uint8        `json:",omitempty"`
	SampleLevelDB float64      `json:",omitempty"`
	SamplePan     float64      `json:",omitempty"`
	Pack          *PackFactory `json:"-"`
	// Battery lanes bind a persistent marching drum by role. Build-gated in
	// the kit: tinygo core builds reject them at preparation time.
	BatteryRole        modeledkit.BandDrumRole `json:",omitempty"`
	BatteryLevelDB     float64                 `json:",omitempty"`
	BatteryPan         float64                 `json:",omitempty"`
	BatteryRollEnabled bool                    `json:",omitempty"`
}

type TrackConfig struct {
	Kind         VoiceKind
	Sample       *SamplerConfig `json:",omitempty"`
	Experimental bool           `json:",omitempty"`
	Guitar       guitar.Params  `json:",omitzero"`
	Acid         acid.Params
	Drums        [drum.LaneCount]drum.Params
	Kit          *[drum.LaneCount]KitLaneBinding
	Modal        modal.Profile `json:",omitempty"`
	Graph        graph.Program
	Vibrato      *expression.VibratoConfig `json:",omitempty"`
	Polyphony    uint8                     `json:",omitzero"` // zero: legacy mono; four: experimental graph pool
	PianoSustain float32                   `json:",omitempty"`
	Piano        *piano.Params             `json:",omitempty"`
	Prepared     StereoVoiceFactory        `json:"-"`
	PreparedClip bool                      `json:"-"`
	Keys         *keyboard.Spec            `json:",omitempty"`
	Brass        *BrassSectionConfig       `json:",omitempty"`
	GainDB       float64
	GainSet      bool
	Pan          float64
	Mute         bool
	Solo         bool
	InsertDrive  *fx.DriveParams
	InsertChain  []TrackEffectConfig `json:",omitempty"`
	SendA        float64
	SendB        float64
	SendPre      bool
	SendAPre     bool
	SendBPre     bool
	BusSFX       bool
	GroupBus     uint8 `json:",omitempty"`
	trackProVoices
	trackStripConfig
}

// SFXSidechain selects the post-fader SFX bus as the music compressor detector.
const (
	MaxTracks    = limits.MaxTracks
	MaxVoices    = limits.MaxVoices
	SFXSidechain = MaxTracks + 1
)

// PatternBank is immutable project data copied into the engine by New.
// Drum slots hold an independent pattern for each synthesized lane.
type PatternBank struct {
	Chain []uint8 `json:",omitempty"` // source order, one pass per slot
	Slots [16]seq.Pattern
	Drums *[16][drum.LaneCount]seq.Pattern
}

type Config struct {
	SampleRate int
	MaxBlock   int
	Tracks     int
	MaxVoices  int
	BPMMilli   int64
	Seed       uint32
	Track      [MaxTracks]TrackConfig
	Patterns   []PatternBank
	Scenes     []Scene
	Song       []SongEntry
	// Meters place the bar and beat lines; empty is 4/4.
	Meters []seq.MeterChange `json:",omitempty"`

	Automation    []cmd.Command    `json:",omitempty"`
	Modulators    []ModulatorSpec  `json:",omitempty"`
	Routes        []RouteSpec      `json:",omitempty"`
	MacroMappings []MacroMapping   `json:",omitempty"`
	Schedule      []ScheduleEvent  `json:",omitempty"`
	Assets        []AudioAsset     `json:",omitempty"`
	Streaming     StreamingFactory `json:"-"`
	Clips         []ClipConfig     `json:",omitempty"`
	LoopSong      bool
	DelayA        *fx.DelayParams
	// TapeA replaces DelayA as the delay return with a tape echo. A config sets
	// at most one of the two.
	TapeA     *tape.Params `json:",omitempty"`
	ReverbB   *fx.ReverbParams
	CompMusic *fx.CompParams
	// MasterBias is an optional DC correction added after the master chain and
	// master gain, immediately before the limiter.
	MasterBiasL float32 `json:",omitempty"`
	MasterBiasR float32 `json:",omitempty"`
	// MasterGainDB is a static gain applied immediately before the master
	// limiter. Zero leaves the existing master path bit-identical.
	MasterGainDB float64
	// MasterLevelDB is the part of MasterGainDB that comes from the score's
	// master level; the rest is the export gain. A live master level moves
	// only this part. With the field zero, the whole of MasterGainDB counts as
	// export gain, so a lane's value is added to it and an authored level in
	// MasterGainDB would count twice. project.compileEngine sets both fields
	// for every host.
	MasterLevelDB float64 `json:",omitempty"`
	// MasterProcessor is prepared by the host before New. It is single-owner
	// callback state, placed after master gain and before the existing limiter.
	MasterProcessor StereoProcessor `json:"-"`
	// PortableEffectsBudget marks a decoded portable image. Hosts producing
	// images also check the effect budget before encoding.
	PortableEffectsBudget bool `json:"-"`
	MusicBusMute          bool
	MusicBusSolo          bool
	SFXBusMute            bool
	SFXBusSolo            bool
	MasterMute            bool
	// MasterSolo is retained as project state; the final output has no peer bus.
	MasterSolo bool
	// CompSidechainTrack is zero for self-detection, a one-based track index,
	// or SFXSidechain for the post-fader SFX bus.
	CompSidechainTrack int
	// ParallelWaitFloor is the shortest time the render thread waits for the
	// parallel lanes to finish one segment. A timeout retires the pool for good:
	// every later render reports FaultParallelWorker and the host must close and
	// recreate the engine to recover. Zero selects DefaultParallelWaitFloor.
	// Raise it for offline renders or tests that run on a heavily loaded
	// machine. Negative values are rejected. It has no effect on builds without
	// parallel rendering.
	ParallelWaitFloor time.Duration `json:"-"`
	// LiveParams lists the authored instrument parameters that scene
	// settings, automation, routes or macros move while they play. It is the
	// last field so that the fields before it keep their offsets in the core
	// kernel, which has none.
	LiveParams []LiveParam `json:",omitempty"`
	// Routing holds the returns beyond one delay or tape and one reverb (slots
	// C to H) and the sends to them. It follows LiveParams for the same reason;
	// a score without extra returns leaves it nil.
	Routing *RoutingConfig `json:",omitempty"`
	// GroupBuses holds up to MaxGroupBuses user-declared intermediate mix buses
	// (native builds only).
	GroupBuses []GroupBusConfig `json:",omitempty"`
	// BandStage places every active track on the shared band stage (band
	// builds only). Nil or disabled leaves the existing mix bit-identical.
	// It is last for the same offset reason as LiveParams above.
	configProVoices
	BandStage *BandStageConfig `json:",omitempty"`
}

// DefaultParallelWaitFloor is the production parallel lane wait floor.
const DefaultParallelWaitFloor = 100 * time.Millisecond

type voiceSlot struct {
	kind                           VoiceKind
	guitar                         *guitar.Voice
	acid                           *acid.Voice
	drums                          *drum.Kit
	graph                          *graph.Voice
	noteIdentity                   uint16
	noteActive                     bool
	expressionGroup                expression.Group
	piano                          *piano.Instrument
	keys                           keyboard.Voice
	keysControl                    keyboard.Controller
	keysFamily                     keyboard.Family
	keysValues                     [keysControlCount]float32
	keysChanged                    uint64 // controls commanded since load, whatever their value
	live                           [liveParamCount]liveParam
	liveChanged                    uint8 // live slots commanded since load
	liveMoving                     bool  // some live slot still glides
	pianoSustain                   float32
	legacyPoly                     *graph.Poly
	graphNote                      uint8
	graphHeld                      bool
	prepared                       StereoVoice
	preparedClip                   bool
	packNotes                      preparedNoteVoice
	poly                           *graph.Pool
	modal                          *modal.Voice
	sampler                        *sample.Pool
	samplerNote                    sample.Handle
	mix                            mix.Track
	targetMix                      mix.Track
	mixSmooth                      float32
	muteGain, muteTarget, muteStep float32
	gainDB, pan                    float32
	insert                         *fx.Drive
	chain                          *trackEffectChain
	align                          *mix.Delay
	sendA                          float32
	sendB                          float32
	targetSendA                    float32
	targetSendB                    float32
	sendSmooth                     float32
	sendAPre, sendBPre             bool
	muted, sourceOff               bool
	soloed                         bool
	busSFX                         bool
	groupBus                       uint8
	acidTarget                     acid.Params
	drumTargets                    [drum.LaneCount]drum.Params
	voiceSlotProVoices
	voiceSlotBandVoices
	voiceSlotStrip
}

type meterAccum struct {
	peak         float32
	power        float64
	peakL, peakR float32
	powerL       float64
	powerR       float64
}

// Engine has fixed command and message rings. The host owns cross-thread
// communication and calls Push only on the render thread.
type Engine struct {
	parameterObserver
	tap                          noteTap
	streamClosed                 bool
	rawPlaying                   bool
	parallel                     *parallelState
	parallelConfig               parallelConfig
	spatial                      spatialState
	sampleRate, maxBlock, tracks int
	paramAlpha                   [paramSlots]float32
	mod                          modState
	macroCurrent                 [16]float32
	macroStart                   [16]float32
	macroTarget                  [16]float32
	macroRampFrames              [16]uint32
	macroRampElapsed             [16]uint32
	macroLayerEnabled            [16]bool
	macroLayerThresholds         [16][4]uint8
	macroLayerThresholdCount     [16]uint8
	macroLayerInitialized        [16]bool
	macroLayerMasks              [16][4]trackMask
	macroLayerRelease            [16]uint8
	macroLayerLevel              [16]uint8
	macroLayerQuiet              [16]uint8
	director                     [MaxTracks]directorTrack
	sceneFadeFrames              uint32
	phraseBars                   uint32
	liveEvents                   bool // set by any live-control op; keeps Bar and MacroReached off for hosts that never drain messages
	lastBarTick                  int64
	bpmMilli                     int64
	tempoChain                   []seq.Clock
	tempoCycleSamples            int64
	voices                       [MaxTracks]voiceSlot
	transport                    seq.Transport
	limiter                      *mix.Limiter
	delayA                       *fx.Delay
	tapeA                        *tapeReturn
	reverbB                      *fx.Reverb
	compMusic                    *fx.Compressor
	routing                      *routingState
	groupBusEngineState
	engineBandStage
	masterLevelEngineState
	compSidechainTrack         int
	masterGain                 float32
	masterProcessor            StereoProcessor
	masterBiasL, masterBiasR   float32
	taps                       []TapFrame
	musicBusMute, musicBusSolo bool
	sfxBusMute, sfxBusSolo     bool
	masterMute, masterSolo     bool
	commands                   [CommandCapacity]cmd.Command
	commandRead, commandWrite  uint16
	messages                   [MessageCapacity]cmd.Message
	performanceMessages        []cmd.Message
	messageRead, messageWrite  uint32
	overflowMessages           [2]cmd.Message
	overflowRead, overflowLen  uint8
	pending                    [CommandCapacity]cmd.Command
	pendingLen                 int
	flushLimit                 int // pending entries that arrived before the command being applied, or -1
	automation                 []cmd.Command
	automationIndex            int
	automationTick             int64
	automationLanes            []automationLane // Distinct parameters the timeline moves.
	automationCycle            int64
	automationOverrideState
	layerMask                   trackMask // effective: layerAuthored gated by the macro layer tables
	layerAuthored               trackMask // set by scenes, OpSetLayerMask and source-off; never by macros
	meterRate, meterBlock       uint32
	stereoMeters                bool
	meterFrames                 uint32
	trackMeter                  [MaxTracks]meterAccum
	returnAMeter, returnBMeter  meterAccum
	musicMeter, sfxMeter        meterAccum
	preMasterMeter, masterMeter meterAccum
	compGR, limiterGR           float32
	hasSFX                      bool
	soloCount                   int
	playheadFrames              int
	faulted                     bool
	patterns                    [MaxTracks]patternTrack
	patternEdit                 seq.Pattern // reused by serialized callback edits; avoids a TinyGo heap temporary
	eventScratch                [128]seq.Event
	renderFrame, renderFrames   int
	// rescheduled is set when a track's events are rebuilt; see prepareRenderFrame.
	rescheduled                  bool
	sceneDefaults                *sceneParameterState
	sceneTick                    int64
	savedParameters              ParameterState
	scenes                       []Scene
	currentScene                 int
	sceneSequence                uint64
	schedule                     []ScheduleEvent
	scheduleIntervals            []scheduleInterval
	scheduleDuration, cycleStart int64
	placementSchedule            bool
	playbackPlacement            uint32
	placementID                  [MaxTracks]uint32
	clipLimit                    int
	clipTemplates                []sample.Voice
	clipAssets                   []AudioAsset
	streaming                    StreamingRuntime
	streamPrefetchCount          int
	clipSpecs                    []ClipConfig
	clipMaxFrames                int64
	clipVoices                   [MaxVoices]clipPlayback
	clipSlots                    [MaxTracks]clipSlotMask
	loopSong, songMode           bool
	songIndex                    int
	songEndTick                  int64
	manualSceneTick              int64
	manualLaunch                 bool
	songTempo                    bool  // a scheduled scene authors a tempo, even one equal to the score tempo
	liveTempo                    bool  // a manual launch or command moved the tempo off the authored chain
	seekTick, seekSample         int64 // where the last seek anchored the transport
	manualPatternTick            [MaxTracks]int64
	graphLFO                     *graphLFOState
}

// TrackCount reports the immutable track count established by New.
func (e *Engine) TrackCount() int { return e.tracks }

// SetStereoMeters turns the per-channel track meter quantities on or off. A host
// calls it before the engine renders, or on the render thread; OpMeterRate
// Arg1 sets the same flag from a command stream.
func (e *Engine) SetStereoMeters(on bool) { e.stereoMeters = on }

// SceneCount reports how many scenes the engine can launch.
func (e *Engine) SceneCount() int { return len(e.scenes) }

// TrackVoiceKind reports the source selected at construction.
func (e *Engine) TrackVoiceKind(track int) VoiceKind {
	if track < 0 || track >= e.tracks {
		return VoiceOff
	}
	return e.voices[track].kind
}

// TrackSamplerNotePlayable is intended for host admission before publication.
func (e *Engine) TrackSamplerNotePlayable(track int, note uint8) bool {
	return track >= 0 && track < e.tracks && e.voices[track].sampler != nil && e.voices[track].sampler.Playable(note)
}

// TrackPackNoteValidator returns the immutable attack map for host admission.
// A nil result means the track is not backed by a pitched sample pack.
func (e *Engine) TrackPackNoteValidator(track int) func(note, velocity uint8) bool {
	playable := e.TrackArticulatedPackNoteValidator(track)
	if playable == nil {
		return nil
	}
	return func(note, velocity uint8) bool { return playable(note, velocity, expression.Sustain) }
}

// TrackArticulatedPackNoteValidator also checks the requested recorded technique.
func (e *Engine) TrackArticulatedPackNoteValidator(track int) func(uint8, uint8, expression.Articulation) bool {
	if track < 0 || track >= e.tracks || e.voices[track].packNotes == nil {
		return nil
	}
	return e.voices[track].packNotes.playable
}

// TrackPolyphonic reports an immutable voice-mode capability to native hosts.
func (e *Engine) TrackPolyphonic(track int) bool {
	return track >= 0 && track < e.tracks && (e.voices[track].poly != nil || e.voices[track].legacyPoly != nil || e.voices[track].packNotes != nil || sampleExpressionEnabled && e.voices[track].sampler != nil || proVoicesEnabled && isProVoiceKind(e.voices[track].kind) && !isProDrumVoiceKind(e.voices[track].kind) || bandVoicesEnabled && isBandVoiceKind(e.voices[track].kind))
}

// MacroValue reports the current and target values for a macro ID. Invalid IDs return zero values.
func (e *Engine) MacroValue(id int) (current, target float32) {
	if id < 0 || id >= len(e.macroCurrent) {
		return 0, 0
	}
	return e.macroCurrent[id], e.macroTarget[id]
}

// CurrentScene reports the last launched scene and its launch sequence.
// The index is -1 before a scene launches.
// Call it only from the goroutine that owns Render.
func (e *Engine) CurrentScene() (int, uint64) { return e.currentScene, e.sceneSequence }

// Playing reports whether the transport is running.
// Call it only from the goroutine that owns Render.
func (e *Engine) Playing() bool { return e.transport.Playing() }

// MasterGain is the factor the master stage applies for Config.MasterGainDB.
// Hosts that need to know whether two configurations render the same audio
// compare these factors.
func MasterGain(db float64) float32 {
	if db == 0 {
		return 1
	}
	return float32(detmath.Pow(10, db/20))
}

func New(cfg Config) (*Engine, error) {
	return NewFromConfig(&cfg)
}

//go:noinline
func NewFromConfig(cfg *Config) (*Engine, error) {
	if cfg == nil {
		return nil, engineError("engine configuration is out of range")
	}
	if cfg.MaxBlock < 1 || cfg.MaxBlock > 4096 || cfg.Tracks < 1 || cfg.Tracks > MaxTracks || cfg.MaxVoices < 1 || cfg.MaxVoices > MaxVoices {
		return nil, engineError("engine configuration is out of range")
	}
	if cfg.PortableEffectsBudget {
		if err := ValidatePortableEffectBudget(cfg); err != nil {
			return nil, err
		}
	}
	if math.IsNaN(cfg.MasterGainDB) || math.IsInf(cfg.MasterGainDB, 0) || cfg.MasterGainDB < -120 || cfg.MasterGainDB > 24 {
		return nil, engineError("master gain is out of range")
	}
	if math.IsNaN(float64(cfg.MasterBiasL)) || math.IsInf(float64(cfg.MasterBiasL), 0) || math.IsNaN(float64(cfg.MasterBiasR)) || math.IsInf(float64(cfg.MasterBiasR), 0) {
		return nil, engineError("invalid master bias")
	}
	bpmMilli := cfg.BPMMilli
	if bpmMilli == 0 {
		bpmMilli = 120_000
	}
	transport, err := seq.NewTransport(cfg.SampleRate, bpmMilli)
	if err != nil {
		return nil, err
	}
	if len(cfg.Meters) != 0 {
		meters, err := seq.NewMeterMap(cfg.Meters)
		if err != nil {
			return nil, err
		}
		transport.SetMeterMap(meters)
	}
	limiter, err := mix.NewLimiter(cfg.SampleRate)
	if err != nil {
		return nil, err
	}
	masterGain := MasterGain(cfg.MasterGainDB)
	e := &Engine{sampleRate: cfg.SampleRate, maxBlock: cfg.MaxBlock, tracks: cfg.Tracks, bpmMilli: bpmMilli, transport: transport, limiter: limiter, masterGain: masterGain, masterBiasL: cfg.MasterBiasL, masterBiasR: cfg.MasterBiasR,
		musicBusMute: cfg.MusicBusMute, musicBusSolo: cfg.MusicBusSolo, sfxBusMute: cfg.SFXBusMute, sfxBusSolo: cfg.SFXBusSolo, masterMute: cfg.MasterMute, masterSolo: cfg.MasterSolo,
		layerMask: (1 << cfg.Tracks) - 1, layerAuthored: (1 << cfg.Tracks) - 1, meterRate: 4, playheadFrames: cfg.SampleRate / 60, manualSceneTick: -1, currentScene: -1, lastBarTick: -1, flushLimit: -1}
	if modulationEnabled {
		for i := 0; i < cfg.Tracks; i++ {
			track := &cfg.Track[i]
			if (track.Kind == VoiceGraph || track.Kind == VoiceGraphPoly) && graph.HasLFO(&track.Graph) {
				e.graphLFO = &graphLFOState{clock: graph.LFOClock{Seed: cfg.Seed}, cycle: -1}
				break
			}
		}
	}
	if err := e.configureParallel(cfg); err != nil {
		return nil, err
	}
	e.spatial.rotation = spatial.ListenerRotation(0, 0, 0)
	e.spatial.music.Init(cfg.SampleRate)
	e.spatial.sfx.Init(cfg.SampleRate)
	for id := 0; id < len(kernel.Params); id++ {
		e.paramAlpha[id] = smoothingAlpha(kernel.ParamID(id), cfg.SampleRate)
	}
	if masterLevelEnabled {
		e.initMasterLevel(cfg)
	}
	for i := range e.manualPatternTick {
		e.manualPatternTick[i] = -1
	}
	if err := e.initEffects(cfg, bpmMilli); err != nil {
		return nil, err
	}
	// Portable kernels never see Routing: kernel images have no field for it,
	// and kernelimage.Encode refuses a config that sets it. A TinyGo engine
	// ignores Routing without an error, so image version 19, which will carry
	// slots C to H, must first make portable kernels build the extra returns
	// or refuse Routing here (host/kernelimage TestNoImageVersionCarriesRoutingYet).
	if returnsEnabled {
		if err := e.initRouting(cfg); err != nil {
			return nil, err
		}
	}
	if groupBusesEnabled {
		if err := e.initGroupBuses(cfg); err != nil {
			return nil, err
		}
	}
	voices, err := e.initTrackVoices(cfg)
	if err != nil {
		return nil, err
	}
	if bandVoicesEnabled && cfg.BandStage != nil {
		if err := e.initBandStage(cfg); err != nil {
			return nil, err
		}
	}
	if trackSidechainEnabled || groupBusesEnabled {
		if err := e.initSidechain(cfg); err != nil {
			return nil, err
		}
	}
	// The core kernel decodes images, which never carry live parameters.
	if modulationEnabled {
		if err := e.checkLiveParams(cfg.LiveParams); err != nil {
			return nil, err
		}
	}
	e.updateMuteTargets()
	e.clipLimit = cfg.MaxVoices - voices
	if voices > cfg.MaxVoices {
		return nil, engineError("engine exceeds maximum voices")
	}
	if err := e.loadPatterns(cfg); err != nil {
		return nil, err
	}
	if err := e.loadArrangement(cfg, bpmMilli); err != nil {
		return nil, err
	}
	if err := e.loadAutomation(cfg); err != nil {
		return nil, err
	}
	e.captureSceneDefaults()
	if err := e.initStreaming(cfg); err != nil {
		return nil, err
	}
	if err := e.loadModulation(cfg); err != nil {
		return nil, err
	}
	return e, nil
}

//go:noinline
func (e *Engine) initEffects(cfg *Config, bpmMilli int64) error {
	var err error
	if cfg.TapeA != nil {
		if !tapeEnabled {
			return engineError("the tape echo is not available in portable kernels")
		}
		if cfg.DelayA != nil {
			return engineError("a score has one delay return: delay or tape")
		}
		e.tapeA, err = newTapeReturn(cfg.SampleRate, bpmMilli)
		if err == nil {
			err = e.tapeA.SetParams(*cfg.TapeA)
		}
		if err != nil {
			return err
		}
		e.tapeA.Reset()
	}
	if cfg.DelayA != nil {
		e.delayA, err = fx.NewDelay(cfg.SampleRate, bpmMilli)
		if err == nil {
			err = e.delayA.SetParams(*cfg.DelayA)
		}
		if err == nil && proVoicesEnabled {
			err = applyDelayAStudio(e.delayA, cfg)
		}
		if err != nil {
			return err
		}
		e.delayA.Reset()
	}
	if cfg.ReverbB != nil {
		e.reverbB, err = fx.NewReverb(cfg.SampleRate)
		if err == nil {
			err = e.reverbB.SetParams(*cfg.ReverbB)
		}
		if err != nil {
			return err
		}
		e.reverbB.Reset()
	}
	if cfg.CompSidechainTrack < 0 || cfg.CompSidechainTrack > cfg.Tracks && cfg.CompSidechainTrack != SFXSidechain || cfg.CompMusic == nil && cfg.CompSidechainTrack != 0 {
		return engineError("invalid compressor sidechain track")
	}
	if cfg.CompMusic != nil {
		e.compMusic, err = fx.NewCompressor(cfg.SampleRate)
		if err == nil {
			err = e.compMusic.SetParams(*cfg.CompMusic)
		}
		if err == nil && proVoicesEnabled {
			err = applyCompMusicStudio(e.compMusic, cfg)
		}
		if err != nil {
			return err
		}
		e.compMusic.Reset()
		e.compSidechainTrack = cfg.CompSidechainTrack
	}
	return nil
}

//go:noinline
func (e *Engine) initTrackVoices(cfg *Config) (int, error) {
	if cfg.MasterProcessor != nil {
		latency := cfg.MasterProcessor.LatencyFrames()
		if latency < 0 || latency > cfg.SampleRate {
			return 0, engineError("invalid master processor latency")
		}
		e.masterProcessor = cfg.MasterProcessor
		e.masterProcessor.Reset()
	}
	var err error
	voices := 0
	maxInsertLatency := 0
	for i := 0; i < cfg.Tracks; i++ {
		n := trackInsertLatency(&cfg.Track[i], cfg.SampleRate)
		if groupBusesEnabled {
			n += e.trackMaxGroupBusLatency(i, cfg.Track[i].GroupBus)
		}
		maxInsertLatency = max(maxInsertLatency, n)
	}
	if groupBusesEnabled {
		maxInsertLatency = max(maxInsertLatency, e.maxGroupBusLatency())
	}
	for i := 0; i < cfg.Tracks; i++ {
		e.patterns[i].active = -1
		for slot := range e.patterns[i].slots {
			e.patterns[i].slots[slot] = seq.Pattern{Len: 16, GatePercent: 55, Seed: cfg.Seed}
		}
		spec := &cfg.Track[i]
		gain := spec.GainDB
		if !spec.GainSet {
			gain = -6
		}
		if math.IsNaN(gain) || math.IsInf(gain, 0) || gain < -60 || gain > 6 || math.IsNaN(spec.Pan) || math.IsInf(spec.Pan, 0) || spec.Pan < -1 || spec.Pan > 1 {
			return 0, engineError("track mixer parameter is out of range")
		}
		if math.IsNaN(spec.SendA) || math.IsInf(spec.SendA, 0) || spec.SendA < 0 || spec.SendA > 1 || spec.SendA > 0 && e.delayA == nil && (!tapeEnabled || e.tapeA == nil) {
			return 0, engineError("track send A is invalid or has no delay return")
		}
		if math.IsNaN(spec.SendB) || math.IsInf(spec.SendB, 0) || spec.SendB < 0 || spec.SendB > 1 || spec.SendB > 0 && e.reverbB == nil {
			return 0, engineError("track send B is invalid or has no reverb return")
		}
		v := &e.voices[i]
		if spec.Polyphony != 0 && spec.Polyphony != 4 || spec.Polyphony == 4 && spec.Kind != VoiceGraph {
			return 0, engineError("polyphony requires a graph track and a four-voice limit")
		}
		e.director[i].gain = 1
		v.kind = spec.Kind
		v.mix = mix.NewTrack(gain, spec.Pan, false)
		if spec.Mute {
			v.mix = mix.Track{}
		}
		e.spatial.tracks[i].gain = float32(detmath.Pow(10, gain/20))
		e.spatial.tracks[i].target = e.spatial.tracks[i].gain
		v.targetMix = v.mix
		v.mixSmooth = e.paramAlpha[kernel.ParamMixGain]
		v.sendSmooth = e.paramAlpha[kernel.ParamMixSendA]
		v.gainDB, v.pan = float32(gain), float32(spec.Pan)
		v.muteGain, v.muteTarget = 1, 1
		v.muteStep = 1 / float32(math.Ceil(float64(kernel.Params[kernel.ParamMixMute].SmoothingMS)*.001*float64(cfg.SampleRate)))
		v.sendA, v.sendB = float32(spec.SendA), float32(spec.SendB)
		v.targetSendA, v.targetSendB = v.sendA, v.sendB
		v.sendAPre, v.sendBPre = spec.SendPre || spec.SendAPre, spec.SendPre || spec.SendBPre
		v.sourceOff, v.muted, v.soloed = spec.Mute, spec.Mute, spec.Solo
		if spec.Solo {
			e.soloCount++
		}
		v.busSFX = spec.BusSFX
		if spec.BusSFX {
			e.hasSFX = true
		}
		v.groupBus = spec.GroupBus
		if stripEnabled {
			if err := e.initStrip(v, spec); err != nil {
				return 0, err
			}
		}
		if spec.InsertDrive != nil && len(spec.InsertChain) > 0 {
			return 0, engineError("legacy drive and insert chain cannot be combined")
		}
		if len(spec.InsertChain) > 0 {
			if spec.Kind == VoiceOff {
				return 0, engineError("silent track cannot have inserts")
			}
			v.chain, err = newTrackEffectChainAtTempo(cfg.SampleRate, e.bpmMilli, spec.InsertChain)
			if err != nil {
				return 0, err
			}
		}
		if spec.InsertDrive != nil {
			if spec.Kind == VoiceOff {
				return 0, engineError("silent track cannot have a drive insert")
			}
			v.insert, err = fx.NewDrive(cfg.SampleRate)
			if err == nil {
				err = v.insert.SetParams(*spec.InsertDrive)
			}
			if err == nil && proVoicesEnabled {
				err = applyDriveStudio(v.insert, spec)
			}
			if err != nil {
				return 0, err
			}
			if bandVoicesEnabled && v.insert != nil && spec.InsertDrive.Mix == 1 && bandDriveStaticEligible(cfg, i) {
				v.insert.SetStaticShape(true)
			}
			v.insert.Reset()
		}
		trackLatency := trackInsertLatency(spec, cfg.SampleRate)
		if groupBusesEnabled {
			trackLatency += e.groupBusLatency(spec.GroupBus)
		}
		if alignFrames := maxInsertLatency - trackLatency; alignFrames > 0 {
			v.align, err = mix.NewDelay(alignFrames)
			if err != nil {
				return 0, alignError(err, i, alignFrames)
			}
		}
		vibrato := spec.Vibrato
		if spec.Graph.Vibrato != nil && spec.Kind != VoiceGraph && spec.Kind != VoiceGraphPoly {
			return 0, engineError("graph vibrato requires a graph voice")
		}
		if spec.Kind == VoiceGraph || spec.Kind == VoiceGraphPoly {
			if spec.Graph.Vibrato != nil && vibrato != nil && *spec.Graph.Vibrato != *vibrato {
				return 0, engineError("conflicting instrument vibrato settings")
			}
			if vibrato == nil {
				vibrato = spec.Graph.Vibrato
			}
		}
		if vibrato != nil {
			if !modulationEnabled {
				return 0, engineError("instrument vibrato requires the modular kernel")
			}
			if spec.Kind != VoiceAcid && spec.Kind != VoiceGraph && spec.Kind != VoiceGraphPoly {
				return 0, engineError("instrument vibrato is unavailable for this voice")
			}
			if err := vibrato.Validate(); err != nil {
				return 0, err
			}
		}
		switch spec.Kind {
		case VoiceOff:
		case VoiceGuitar:
			if !spec.Experimental {
				return 0, engineError("guitar requires explicit experimental opt-in")
			}
			voices++
			v.guitar, err = guitar.New(cfg.SampleRate, spec.Guitar)
		case VoiceAcid:
			voices++
			v.acid, err = acid.New(cfg.SampleRate)
			if err == nil && spec.Acid != (acid.Params{}) {
				err = v.acid.SetParams(spec.Acid)
			}
			if err == nil {
				v.acidTarget = v.acid.Params()
			}
			if err == nil && vibrato != nil {
				err = v.acid.ConfigureVibrato(*vibrato)
			}
		case VoiceDrums:
			e.patterns[i].drumSlots = new([16][drum.LaneCount]seq.Pattern)
			for slot := range e.patterns[i].drumSlots {
				for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
					e.patterns[i].drumSlots[slot][lane] = e.patterns[i].slots[slot]
				}
			}
			var drumVoices int
			v.drums, drumVoices, err = prepareDrumKit(spec, cfg.SampleRate, cfg.Seed, false)
			voices += drumVoices
			if err == nil && proVoicesEnabled {
				err = applyDrumStudio(v.drums, spec)
			}
			if err == nil {
				for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
					v.drumTargets[lane] = v.drums.Params(lane)
				}
				if bandVoicesEnabled {
					e.setDrumBandRank(i)
				}
			}
		case VoiceModal:
			voices += modal.MaxVoices
			v.modal, err = modal.NewVoice(spec.Modal, cfg.SampleRate)
			if err == nil {
				// The vibraphone's damper pedal is the piano pedal's control.
				err = v.modal.SetSustain(spec.PianoSustain)
				v.pianoSustain = spec.PianoSustain
			}
		case VoiceSample:
			if spec.Sample == nil || int(spec.Sample.Asset) >= len(cfg.Assets) || spec.Sample.Voices < 1 || spec.Sample.Voices > 32 {
				return 0, engineError("invalid sampler configuration")
			}
			a := cfg.Assets[spec.Sample.Asset]
			region := sample.Region{Left: a.Left, Right: a.Right, SampleRate: a.SampleRate, RootKey: spec.Sample.RootKey, End: len(a.Left), Loop: spec.Sample.Loop, LoopEnd: len(a.Left)}
			v.sampler, err = sample.NewPool(cfg.SampleRate, int(spec.Sample.Voices), region)
			voices += int(spec.Sample.Voices)
		case VoiceAudio:
		case VoiceGraph:
			program := spec.Graph
			program.Vibrato = vibrato
			if err = validateGraphModulators(&program, cfg.Modulators, i); err != nil {
				return 0, err
			}
			if spec.Polyphony == 4 {
				voices += 4
				v.poly, err = graph.NewPoolFromProgramWithModulators(&program, cfg.SampleRate, &e.mod.scaled)
			} else {
				voices++
				v.graph, err = graph.NewVoiceFromProgramWithModulators(&program, cfg.SampleRate, &e.mod.scaled)
			}
			if modulationEnabled && err == nil && e.graphLFO != nil {
				if v.poly != nil {
					v.poly.BindLFOClock(&e.graphLFO.clock)
				} else {
					v.graph.BindLFOClock(&e.graphLFO.clock)
				}
			}
			if modulationEnabled && err == nil {
				err = v.initLiveParams(i, spec, cfg.LiveParams)
			}
		case VoicePiano:
			if piano.StudioEnabled && spec.Piano != nil {
				if err = spec.Piano.Validate(); err != nil {
					return 0, err
				}
				voices += max(piano.MaxVoices, spec.Piano.Voices)
				v.piano, err = piano.NewWithParams(cfg.SampleRate, *spec.Piano)
			} else {
				voices += piano.MaxVoices
				v.piano, err = piano.New(cfg.SampleRate)
			}
			if err == nil {
				err = v.piano.SetSustain(spec.PianoSustain)
				v.pianoSustain = spec.PianoSustain
			}
		case VoiceKeys:
			if !keysEnabled {
				return 0, engineError("keyboard module is unavailable")
			}
			if keyboard.Prepare == nil {
				return 0, engineError("keyboard factory is unavailable")
			}
			if err = spec.Keys.Validate(); err != nil {
				return 0, err
			}
			limit := spec.Keys.Controls[127]
			if limit < 1 || limit > keyboard.MaxVoices || float32(int(limit)) != limit {
				return 0, engineError("keyboard voice limit must be one to eight")
			}
			voices += int(limit)
			v.keys, err = keyboard.Prepare(cfg.SampleRate, spec.Keys)
			if err == nil {
				if v.keys == nil {
					return 0, engineError("keyboard factory returned no voice")
				}
				v.pianoSustain = spec.Keys.Controls[keyboard.SustainControl]
				err = v.keys.SetSustain(v.pianoSustain)
				v.initKeysControls(spec.Keys)
			}
		case VoiceGraphPoly:
			voices += graph.PolyVoices
			program := spec.Graph
			program.Vibrato = vibrato
			if err = validateGraphModulators(&program, cfg.Modulators, i); err != nil {
				return 0, err
			}
			v.legacyPoly, err = graph.NewPolyFromProgramWithModulators(&program, cfg.SampleRate, &e.mod.scaled)
			if modulationEnabled && err == nil && e.graphLFO != nil {
				v.legacyPoly.BindLFOClock(&e.graphLFO.clock)
			}
			if modulationEnabled && err == nil {
				err = v.initLiveParams(i, spec, cfg.LiveParams)
			}
		case VoicePrepared:
			if spec.Prepared == nil || spec.Prepared.VoiceCount() < 1 || spec.Prepared.VoiceCount() > 32 {
				return 0, engineError("prepared audio voice budget is invalid")
			}
			voices += spec.Prepared.VoiceCount()
			v.preparedClip = spec.PreparedClip
			v.prepared, err = spec.Prepared.NewStereoVoice(cfg.SampleRate)
			if err == nil && v.prepared == nil {
				return 0, engineError("prepared audio factory returned no voice")
			}
			v.packNotes, _ = v.prepared.(preparedNoteVoice)
		case VoiceWavetable, VoiceGranular:
			if !proVoicesEnabled {
				return 0, engineError("unknown voice kind")
			}
			var proVoices int
			proVoices, err = e.initProVoice(i, spec, cfg)
			voices += proVoices
		case VoiceBrassSection, VoiceBandChimes:
			if !bandVoicesEnabled {
				return 0, engineError("unknown voice kind")
			}
			var bandVoices int
			bandVoices, err = e.initBandVoice(i, spec, cfg)
			voices += bandVoices
		default:
			if proVoicesEnabled && isProVoiceKind(spec.Kind) {
				var proVoices int
				proVoices, err = e.initProVoice(i, spec, cfg)
				voices += proVoices
				break
			}
			return 0, engineError("unknown voice kind")
		}
		if err != nil {
			return 0, err
		}
	}
	if groupBusesEnabled {
		if err := e.initTrackPDCDelays(cfg, maxInsertLatency); err != nil {
			return 0, err
		}
	}
	return voices, nil
}

//go:noinline
func (e *Engine) loadPatterns(cfg *Config) error {
	if len(cfg.Patterns) != 0 && len(cfg.Patterns) != cfg.Tracks {
		return engineError("pattern bank count must match tracks")
	}
	// Iterate the fixed banks by address. Copying the bank before validation
	// makes TinyGo scalarize all 16 chord arrays into a large load routine.
	for track := range cfg.Patterns {
		bank := &cfg.Patterns[track]
		if len(bank.Chain) > 32 {
			return engineError("source chain exceeds 32 entries")
		}
		for i, slot := range bank.Chain {
			if slot >= 16 || bank.Slots[slot].Len == 0 {
				return engineError("source chain references an empty slot")
			}
			e.patterns[track].sourceChain[i] = slot
		}
		e.patterns[track].sourceChainLen = uint8(len(bank.Chain))
		isDrum := e.voices[track].kind == VoiceDrums || proVoicesEnabled && isProDrumVoiceKind(e.voices[track].kind)
		if isDrum != (bank.Drums != nil) {
			return engineError("pattern bank kind differs from track")
		}
		for slot := range bank.Slots {
			pattern := &bank.Slots[slot]
			if !sampleExpressionEnabled && e.voices[track].kind == VoiceSample && pattern.Expression != nil {
				return engineError("sampler expression requires the modular kernel")
			}
			if sampleExpressionEnabled && e.voices[track].sampler != nil && pattern.Expression != nil {
				for i, point := range pattern.Expression {
					if i >= int(pattern.Len) {
						break
					}
					if point.Set && point.Timbre != .5 {
						return engineError("sampler timbre expression is not supported")
					}
				}
			}
			if e.voices[track].kind == VoicePiano && pattern.Expression != nil {
				return engineError("piano voices do not support per-note expression")
			}
			if keysEnabled && e.voices[track].kind == VoiceKeys && pattern.Expression != nil {
				return engineError("keyboard voices do not support per-note expression")
			}
			if pattern.Len == 0 {
				if pattern.Performance != nil || pattern.Chords != [64]seq.ChordStep{} {
					return engineError("unused slot contains chord payload")
				}
				if isDrum {
					for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
						if bank.Drums[slot][lane].Len != 0 {
							return engineError("unused drum slot contains lane data")
						}
					}
				}
				continue
			}
			if pattern.Validate() != nil {
				return engineError("invalid preloaded pattern")
			}
			if e.voices[track].kind == VoicePiano && !validPianoPattern(pattern) {
				return engineError("piano notes must be MIDI 21 to 108")
			}
			if keysEnabled && e.voices[track].kind == VoiceKeys && !validPianoPattern(pattern) {
				return engineError("keyboard notes must be MIDI 21 to 108")
			}
			for step := uint8(0); step < pattern.Len; step++ {
				kind := e.voices[track].kind
				if pattern.Chords[step].Count > 0 && e.voices[track].poly == nil && kind != VoicePiano && (!sampleChordsEnabled || kind != VoiceSample && kind != VoicePrepared) && (!keysEnabled || kind != VoiceKeys) && (!proVoicesEnabled || !isProVoiceKind(kind) || isProDrumVoiceKind(kind)) && (!bandVoicesEnabled || !isBandVoiceKind(kind)) {
					return engineError("chord pattern requires a polyphonic graph track")
				}
			}
			if err := e.preparePerformedTrack(track, pattern); err != nil {
				return err
			}
			loaded := &e.patterns[track].slots[slot]
			*loaded = *pattern
			if pattern.Performance != nil {
				cloned := *pattern.Performance
				cloned.Notes = append([]seq.PerformedNote(nil), pattern.Performance.Notes...)
				cloned.Groups = append([]seq.ControlGroup(nil), pattern.Performance.Groups...)
				for i := range cloned.Groups {
					cloned.Groups[i].Points = append([]seq.GroupPoint(nil), cloned.Groups[i].Points...)
				}
				for i := range cloned.Notes {
					cloned.Notes[i].Expressions = append([]seq.PerformedExpression(nil), cloned.Notes[i].Expressions...)
				}
				loaded.Performance = &cloned
			}
			// Copy expression once before rendering. Internal pattern revisions and
			// held gates share this immutable storage, never caller-owned memory.
			if pattern.Expression != nil {
				cloned := new([64]seq.Expression)
				*cloned = *pattern.Expression
				loaded.Expression = cloned
			}
			if !isDrum {
				continue
			}
			for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
				lanePattern := &bank.Drums[slot][lane]
				if lanePattern.Len != pattern.Len || lanePattern.StepTicks != pattern.StepTicks || lanePattern.SwingPermille != pattern.SwingPermille || lanePattern.GatePercent != pattern.GatePercent || lanePattern.Seed != pattern.Seed || seq.HumanizeEnabled && lanePattern.Humanize != pattern.Humanize || lanePattern.Transpose != 0 || lanePattern.Validate() != nil {
					return engineError("invalid preloaded drum lane")
				}
				for step := uint8(0); step < lanePattern.Len; step++ {
					decoded, _ := seq.UnpackStep(lanePattern.Steps[step])
					if decoded.Gate && (decoded.Tie || decoded.Note != uint8(lane)) {
						return engineError("drum lane step has wrong routing")
					}
				}
				e.patterns[track].drumSlots[slot][lane] = *lanePattern
				if lanePattern.Expression != nil {
					cloned := new([64]seq.Expression)
					*cloned = *lanePattern.Expression
					e.patterns[track].drumSlots[slot][lane].Expression = cloned
				}
			}
		}
	}
	capacity := 0
	for track := range cfg.Patterns {
		if state := e.patterns[track].performed; state != nil {
			capacity += len(state.events)
		}
	}
	if capacity > 0 {
		size := len(e.messages)
		for size < capacity+len(e.messages) {
			size <<= 1
		}
		e.performanceMessages = make([]cmd.Message, size)
	}
	return nil
}

//go:noinline
func (e *Engine) loadArrangement(cfg *Config, bpmMilli int64) error {
	if len(cfg.Scenes) > 1<<16 || len(cfg.Song) > 1<<16 {
		return engineError("arrangement exceeds the wire index range")
	}
	// A synced delay must fit its buffer at the slowest tempo the song reaches.
	slowest := bpmMilli
	for _, scene := range cfg.Scenes {
		for _, setting := range scene.Settings {
			if setting.ID == kernel.ParamGlobalTempo {
				// An out-of-range value fails the range check below.
				slowest = min(slowest, sceneTempoMilli(setting))
			}
		}
	}
	for _, scene := range cfg.Scenes {
		for track, binding := range scene.Track {
			if binding.Mode > SceneClip || track >= cfg.Tracks && binding.Mode != SceneKeep || binding.Mode == SceneSlot && binding.Slot >= 16 || binding.Mode == SceneClip && (int(binding.Clip) >= len(cfg.Clips) || cfg.Track[track].Kind != VoiceAudio) {
				return engineError("scene binding is out of range")
			}
		}
		type parameterAddress struct {
			track uint8
			id    kernel.ParamID
		}
		seen := make(map[parameterAddress]bool, len(scene.Settings))
		for position, setting := range scene.Settings {
			address := parameterAddress{track: setting.Track, id: setting.ID}
			spec, ok := kernel.Param(setting.ID)
			// A scene's tempo comes first: launching it applies the tempo before
			// the patterns and delay division that use it.
			if !ok || !spec.Live && setting.ID != kernel.ParamGlobalTempo || seen[address] || setting.ID == kernel.ParamGlobalTempo && position != 0 {
				return engineError("scene parameter setting is invalid")
			}
			seen[address] = true
			syncedDelay := setting.Division != fx.FreeDelay
			if syncedDelay {
				tapeTime := setting.ID == kernel.ParamFxTapeTime && tapeEnabled && e.tapeA != nil
				if !tapeTime && (setting.ID != kernel.ParamFxDelayTime || e.delayA == nil) || setting.Division.String() == "invalid" || setting.Value != 0 {
					return engineError("scene delay division is invalid")
				}
				if tapeTime {
					params := e.tapeA.Params()
					params.Division, params.TimeMs = setting.Division, 0
					if err := params.ValidateTempo(slowest); err != nil {
						return err
					}
				} else {
					params := e.delayA.Params()
					params.Division, params.TimeMs = setting.Division, 0
					if err := params.ValidateTempo(slowest); err != nil {
						return err
					}
				}
			}
			off := spec.Off && math.IsInf(float64(setting.Value), -1)
			if spec.Scope == "track" && int(setting.Track) >= cfg.Tracks || spec.Scope == "global" && setting.Track != 0xff {
				return engineError("scene parameter owner is out of range")
			}
			if chorusEnabled && setting.ID >= kernel.ParamChorusRate && setting.ID <= kernel.ParamChorusMix && (int(setting.Track) >= cfg.Tracks || !ChorusControlFits(&cfg.Track[setting.Track])) {
				return engineError("chorus scene setting requires exactly one chorus insert")
			}
			if serialChainLiveEnabled && setting.ID >= kernel.ParamTrackEqFrequency && setting.ID <= kernel.ParamTrackEqGain && (int(setting.Track) >= cfg.Tracks || !EqControlFits(&cfg.Track[setting.Track])) {
				return engineError("eq scene setting requires exactly one eq insert")
			}
			if serialChainLiveEnabled && setting.ID >= kernel.ParamTrackDriveGain && setting.ID <= kernel.ParamTrackDriveMix && (int(setting.Track) >= cfg.Tracks || !DriveControlFits(&cfg.Track[setting.Track])) {
				return engineError("drive scene setting requires exactly one drive insert")
			}
			if insertParamsEnabled {
				if err := insertControlError(cfg, setting.Track, setting.ID, setting.Value, setting.Value, "scene setting"); err != nil {
					return err
				}
			}
			if keysEnabled && isKeysControl(setting.ID) && (int(setting.Track) >= cfg.Tracks || !KeysControlFits(&cfg.Track[setting.Track], setting.ID)) {
				return engineError("keyboard scene setting needs a keyboard track of its family")
			}
			if math.IsNaN(float64(setting.Value)) || math.IsInf(float64(setting.Value), 0) && !off || !syncedDelay && !off && (setting.Value < spec.Min || setting.Value > spec.Max) {
				return engineError("scene parameter value is out of range")
			}
			if !syncedDelay && spec.Curve == "toggle" && setting.Value != 0 && setting.Value != 1 {
				return engineError("scene toggle value is out of range")
			}
		}
	}
	for _, entry := range cfg.Song {
		if int(entry.Scene) >= len(cfg.Scenes) || entry.Bars < 1 || entry.Bars > 999 {
			return engineError("song entry is out of range")
		}
	}
	e.scenes = make([]Scene, len(cfg.Scenes))
	for i := range cfg.Scenes {
		e.scenes[i] = cfg.Scenes[i]
		e.scenes[i].Settings = append([]SceneSetting(nil), cfg.Scenes[i].Settings...)
	}
	if len(cfg.Song) != 0 && len(cfg.Schedule) != 0 {
		return engineError("song and schedule are mutually exclusive")
	}
	e.schedule = append([]ScheduleEvent(nil), cfg.Schedule...)
	if len(cfg.Song) != 0 {
		e.schedule = LowerSong(cfg.Song, e.MeterMap())
	}
	if err := e.prepareClips(cfg); err != nil {
		return err
	}
	if err := e.validateSchedule(); err != nil {
		return err
	}
	e.loopSong = cfg.LoopSong
	for _, event := range e.schedule {
		if event.Kind == ScheduleTempo {
			slowest = min(slowest, int64(event.ID))
		}
	}
	if e.delayA != nil && e.delayA.Params().ValidateTempo(slowest) != nil {
		return engineError("delay division does not fit the slowest scene tempo")
	}
	if tapeEnabled && e.tapeA != nil && e.tapeA.Params().ValidateTempo(slowest) != nil {
		return engineError("tape echo division does not fit the slowest scene tempo")
	}
	if err := e.validateChainTempo(slowest); err != nil {
		return err
	}
	return e.buildTempoChain()
}

func (e *Engine) Push(c cmd.Command) bool {
	if c.Validate(uint8(e.tracks)) != nil || e.AvailableCommands() < 1 {
		return false
	}
	e.commands[e.commandWrite%uint16(len(e.commands))] = c
	e.commandWrite++
	return true
}

// PushAtFrame queues a command to fire at the given intra-block sample
// offset within the next rendered block. The command must be an immediate
// (Tick == 0) command; frame is a sample offset, not a tick. Deferred
// entries past the block end fire at frame 0 of the following block.
func (e *Engine) PushAtFrame(c cmd.Command, frame int) bool {
	if frame < 0 || c.Tick != 0 || c.Validate(uint8(e.tracks)) != nil || e.AvailableCommands() < 1 {
		return false
	}
	c.Tick = -int64(frame) - 1
	e.commands[e.commandWrite%uint16(len(e.commands))] = c
	e.commandWrite++
	return true
}

// PushBatch accepts all commands or none, including on queue exhaustion.
func (e *Engine) PushBatch(commands []cmd.Command) bool {
	if len(commands) > e.AvailableCommands() {
		return false
	}
	for _, command := range commands {
		if command.Validate(uint8(e.tracks)) != nil {
			return false
		}
	}
	for _, command := range commands {
		e.commands[e.commandWrite%uint16(len(e.commands))] = command
		e.commandWrite++
	}
	return true
}

// CommandCapacity is the fixed command and pending-command capacity.
const CommandCapacity = 512

// MessageCapacity is the status ring size, the same in every build so native and
// WASM engines keep the same messages under the same drain schedule. One
// emission of stereo meters for 64 tracks is 384 messages (six per track) plus
// 16 others; the sixteen-track core build needs 112.
const MessageCapacity = 512

// AvailableCommands includes commands waiting for a future tick. Only the
// render owner may inspect or mutate the engine's queues.
func (e *Engine) AvailableCommands() int {
	queued := int(e.commandWrite - e.commandRead)
	return min(len(e.commands)-queued, len(e.pending)-e.pendingLen-queued)
}

// PushCommittedBatch publishes a saved edit and its seek defaults together.
// Preview commands use Push and never change the saved reconstruction state.
// Like PushBatch, this method belongs exclusively to the render owner.
func (e *Engine) PushCommittedBatch(commands []cmd.Command) bool {
	if len(commands) > e.AvailableCommands() || !e.PushBatch(commands) {
		return false
	}
	for _, c := range commands {
		if c.Op == cmd.OpSetParam {
			id := kernel.ParamID(c.Index)
			if insertParamsEnabled {
				id = e.canonicalInsertParam(c.Track, id) // one saved value for a control with two addresses
			}
			e.savedParameters.Set(c.Track, id, math.Float32frombits(c.Arg0))
		}
	}
	return true
}

// InjectFault lets a host report malformed wire input without dropping it.
func (e *Engine) InjectFault(code uint16) { e.fault(code) }

func (e *Engine) Poll(m *cmd.Message) bool {
	if m == nil {
		return false
	}
	messages := e.messageStorage()
	mask := uint32(len(messages) - 1)
	if e.messageRead != e.messageWrite {
		*m = messages[e.messageRead&mask]
		e.messageRead++
		return true
	}
	if e.overflowRead < e.overflowLen {
		*m = e.overflowMessages[e.overflowRead]
		e.overflowRead++
		return true
	}
	return false
}

func (e *Engine) Reset() {
	// Faulted/retired native jobs keep ownership until host teardown.
	if e.parallelRetired() {
		return
	}
	_ = e.setChainTempo(e.bpmMilli)
	for i := 0; i < e.tracks; i++ {
		e.resetVoice(i)
		e.patterns[i].active = -1
		e.patterns[i].eventCount, e.patterns[i].eventIndex = 0, 0
		e.patterns[i].heldValid = false
		e.tapRelease(i, e.transport.Tick())
		e.patterns[i].playingNote = 0
		e.patterns[i].chainLen = 0
		e.patterns[i].chainArmed = false
		e.patterns[i].chainRepeat = 0
	}
	if tapeEnabled && e.tapeA != nil {
		// Set the authored tempo first: Reset snaps the read head to the current
		// target, and a later tempo change would glide it across the cleared buffer.
		_ = e.tapeA.SetTempo(e.bpmMilli)
	}
	e.resetSignalHistory()
	if bandVoicesEnabled {
		e.resetBandStage()
	}
	meterMap := e.transport.MeterMap()
	e.transport, _ = seq.NewTransport(e.sampleRate, e.bpmMilli)
	e.transport.SetMeterMap(meterMap)
	if modulationEnabled && e.graphLFO != nil {
		e.graphLFO.absolute, e.graphLFO.cycle, e.graphLFO.loopStart = 0, -1, 0
		e.graphLFO.clock.Sample, e.graphLFO.clock.Playing = 0, false
	}
	if e.delayA != nil {
		_ = e.delayA.SetTempo(e.bpmMilli)
	}
	e.commandRead, e.commandWrite, e.messageRead, e.messageWrite = 0, 0, 0, 0
	e.overflowRead, e.overflowLen = 0, 0
	e.automationIndex, e.automationTick = 0, -1
	if automationOverrideEnabled {
		e.clearAutomationOverrides()
	}
	e.pendingLen, e.meterBlock = 0, 0
	e.liveEvents, e.phraseBars, e.lastBarTick = false, 0, -1
	e.macroLayerEnabled = [16]bool{}
	e.playheadFrames = e.sampleRate / 60
	e.renderFrame, e.renderFrames = 0, 0
	e.layerMask, e.layerAuthored = trackMask(1)<<e.tracks-1, trackMask(1)<<e.tracks-1
	e.songMode, e.songIndex, e.songEndTick = false, 0, 0
	e.liveTempo, e.seekTick, e.seekSample = false, 0, 0
	e.resetClips()
	e.manualSceneTick = -1
	e.currentScene = -1
	for i := range e.manualPatternTick {
		e.manualPatternTick[i] = -1
	}
	e.resetDirector()
	e.faulted = false
}

// syncTempo moves the delay and the event schedule to a changed tempo. It
// reports false after a fault.
func (e *Engine) syncTempo(scheduled *int64) bool {
	tempo := e.transport.BPMMilli()
	if tempo == *scheduled {
		return true
	}
	if e.delayA != nil && e.delayA.SetTempo(tempo) != nil || tapeEnabled && e.tapeA != nil && e.tapeA.SetTempo(tempo) != nil || e.setChainTempo(tempo) != nil {
		e.fault(FaultDelayTempo)
		return false
	}
	e.scheduleAll()
	*scheduled = tempo
	return !e.faulted
}

func (e *Engine) Render(outL, outR []float32) {
	if len(outL) != len(outR) || len(outL) < 1 || len(outL) > e.maxBlock {
		clear(outL)
		clear(outR)
		e.fault(FaultRenderBlock)
		return
	}
	clear(outL)
	clear(outR)
	clear(e.spatial.taps)
	if e.faulted {
		return
	}
	e.renderFrame = 0
	e.drainCommands()
	e.prepareStreamWindows(len(outL))
	if e.faulted {
		return
	}
	e.renderFrames = len(outL)
	e.renderFrame = 0
	e.scheduleAll()
	if e.faulted {
		return
	}
	scheduledTempo := e.transport.BPMMilli()
	var blockPeak float32
	for frame := 0; frame < len(outL); {
		if !e.prepareRenderFrame(frame, &scheduledTempo, outL, outR) {
			return
		}
		count := 1
		if e.parallelAvailable() {
			count = e.parallelSegmentFrames(len(outL) - frame)
			faultFrame, fault := e.parallelPrepareSegment(frame, count)
			if fault != 0 && faultFrame == frame {
				e.fault(fault)
				clear(outL[frame:])
				clear(outR[frame:])
				return
			}
		}
		for offset := 0; offset < count; offset++ {
			if offset > 0 && !e.prepareRenderFrame(frame, &scheduledTempo, outL, outR) {
				return
			}
			peak, ok := e.renderMixedFrame(frame, outL, outR)
			if !ok {
				return
			}
			blockPeak = max(blockPeak, peak)
			e.advanceRenderFrame()
			frame++
		}
		e.parallelEndSegment()
	}
	for i := 0; i < e.pendingLen; i++ {
		if t := e.pending[i].Tick; t < 0 {
			e.pending[i].Tick = min(int64(-1), t+int64(len(outL)))
		}
	}
	e.finishRender(len(outL), blockPeak)
}

func accumulateMeter(m *meterAccum, left, right float32) {
	if left == 0 && right == 0 {
		// A zero frame raises no peak (every peak is at least zero) and adds
		// zero to every sum, so silence skips the arithmetic.
		return
	}
	peak := float32(math.Max(math.Abs(float64(left)), math.Abs(float64(right))))
	m.peak = max(m.peak, peak)
	m.power += float64((float64(float64(left)*float64(left)) + float64(float64(right)*float64(right))) * .5)
	m.peakL = max(m.peakL, float32(math.Abs(float64(left))))
	m.peakR = max(m.peakR, float32(math.Abs(float64(right))))
	m.powerL += float64(float64(left) * float64(left))
	m.powerR += float64(float64(right) * float64(right))
}

func smoothingAlpha(id kernel.ParamID, sampleRate int) float32 {
	return float32(1 - detmath.Exp(-1/(float64(kernel.Params[id].SmoothingMS)*.001*float64(sampleRate))))
}

func (e *Engine) emitMeters(masterBlockPeak float32) {
	tick := e.transport.Tick()
	// Four more messages per track must fit beside the rest of the emission, or
	// a full ring would drop the master message that closes the frame. When the ring
	// is too full for them, tracks report mono pairs only; hosts treat missing stereo
	// quantities as equal channels.
	stereo := e.stereoMeters && int(e.messageWrite-e.messageRead)+e.tracks*6+16 <= len(e.messages)
	for track := 0; track < e.tracks; track++ {
		e.emitMeterPair(uint8(track), &e.trackMeter[track], tick)
		if stereo {
			e.emitStereoMeter(uint8(track), &e.trackMeter[track], tick)
		}
		e.trackMeter[track] = meterAccum{}
	}
	e.emitMeterPair(0xf0, &e.returnAMeter, tick)
	e.emitMeterPair(0xf1, &e.returnBMeter, tick)
	e.emitMeterPair(0xf2, &e.musicMeter, tick)
	e.emitMeterPair(0xf3, &e.sfxMeter, tick)
	e.emitMeterPair(0xfd, &e.preMasterMeter, tick)
	e.emit(cmd.Message{Kind: cmd.Meter, Track: 0xff, A: 0, B: math.Float32bits(masterBlockPeak), Tick: tick})
	e.emit(cmd.Message{Kind: cmd.Meter, Track: 0xfc, A: 2, B: math.Float32bits(e.compGR), Tick: tick})
	e.emit(cmd.Message{Kind: cmd.Meter, Track: 0xfb, A: 2, B: math.Float32bits(e.limiterGR), Tick: tick})
	e.emit(cmd.Message{Kind: cmd.Meter, Track: 0xff, A: 1, B: math.Float32bits(meterRMS(&e.masterMeter, e.meterFrames)), Tick: tick})
	e.masterMeter = meterAccum{}
	e.returnAMeter, e.returnBMeter = meterAccum{}, meterAccum{}
	e.musicMeter, e.sfxMeter, e.preMasterMeter = meterAccum{}, meterAccum{}, meterAccum{}
	e.compGR, e.limiterGR, e.meterFrames = 0, 0, 0
}

func (e *Engine) emitMeterPair(track uint8, meter *meterAccum, tick int64) {
	e.emit(cmd.Message{Kind: cmd.Meter, Track: track, A: 0, B: math.Float32bits(meter.peak), Tick: tick})
	e.emit(cmd.Message{Kind: cmd.Meter, Track: track, A: 1, B: math.Float32bits(meterRMS(meter, e.meterFrames)), Tick: tick})
}

// emitStereoMeter adds quantities 2 to 5: left peak, right peak, left RMS and
// right RMS. The mono pair keeps its meaning.
func (e *Engine) emitStereoMeter(track uint8, meter *meterAccum, tick int64) {
	var rmsL, rmsR float32
	if e.meterFrames != 0 {
		rmsL = float32(math.Sqrt(meter.powerL / float64(e.meterFrames)))
		rmsR = float32(math.Sqrt(meter.powerR / float64(e.meterFrames)))
	}
	e.emit(cmd.Message{Kind: cmd.Meter, Track: track, A: 2, B: math.Float32bits(meter.peakL), Tick: tick})
	e.emit(cmd.Message{Kind: cmd.Meter, Track: track, A: 3, B: math.Float32bits(meter.peakR), Tick: tick})
	e.emit(cmd.Message{Kind: cmd.Meter, Track: track, A: 4, B: math.Float32bits(rmsL), Tick: tick})
	e.emit(cmd.Message{Kind: cmd.Meter, Track: track, A: 5, B: math.Float32bits(rmsR), Tick: tick})
}

func meterRMS(meter *meterAccum, frames uint32) float32 {
	if frames == 0 {
		return 0
	}
	return float32(math.Sqrt(meter.power / float64(frames)))
}

func (e *Engine) setMacroPosition(id uint16, value float32) {
	e.macroCurrent[id], e.macroStart[id], e.macroTarget[id] = value, value, value
	e.macroRampFrames[id], e.macroRampElapsed[id] = 0, 0
}

func (e *Engine) advanceMacroRamps() {
	for id, total := range e.macroRampFrames {
		if total == 0 {
			continue
		}
		elapsed := e.macroRampElapsed[id] + 1
		if elapsed >= total {
			e.macroCurrent[id] = e.macroTarget[id]
			e.macroRampFrames[id], e.macroRampElapsed[id] = 0, 0
			if e.liveEvents {
				e.emit(cmd.Message{Kind: cmd.MacroReached, Track: uint8(id), Tick: e.transport.Tick()})
			}
			continue
		}
		e.macroRampElapsed[id] = elapsed
		e.macroCurrent[id] = e.macroStart[id] + (e.macroTarget[id]-e.macroStart[id])*float32(elapsed)/float32(total)
	}
}

func noteKey(c *cmd.Command, melodic bool) uint16 {
	if c.Op == cmd.OpNoteOn && melodic && c.Arg1 != cmd.LiveIdentity && c.Index == 0 {
		return uint16(uint8(c.Arg0))
	}
	return c.Index
}

// causalTick defers an immediate live note command past an earlier pending
// command for the same note using negative Tick (-frame-1) encoding.
func (e *Engine) causalTick(c *cmd.Command) int64 {
	op := c.Op
	if op != cmd.OpNoteOn && op != cmd.OpNoteOff && op != cmd.OpNoteExpression && op != cmd.OpNoteVibrato && op != cmd.OpBindNoteGroup {
		return c.Tick
	}
	melodic := int(c.Track) < e.tracks && e.voices[c.Track].kind != VoiceDrums && (!proVoicesEnabled || !isProDrumVoiceKind(e.voices[c.Track].kind))
	cKey := noteKey(c, melodic)
	cWild := melodic && op == cmd.OpNoteOff && (cKey == 0 || cKey == 0xffff)
	bt, out := min(int64(-1), c.Tick), c.Tick
	for j := 0; j < e.pendingLen; j++ {
		p := &e.pending[j]
		if p.Track != c.Track || p.Tick > 0 {
			continue
		}
		pKey := noteKey(p, melodic)
		if pKey != cKey && !cWild && !(melodic && p.Op == cmd.OpNoteOff && (pKey == 0 || pKey == 0xffff)) {
			continue
		}
		pt := min(int64(-1), p.Tick)
		if p.Op == cmd.OpNoteOn && (op == cmd.OpNoteOff || op == cmd.OpNoteOn) {
			if pt <= bt {
				out = min(out, pt-1)
			}
		} else if (p.Op == cmd.OpNoteOn || (op == cmd.OpNoteOn && p.Op == cmd.OpNoteOff)) && pt < bt {
			out = min(out, pt)
		}
	}
	return out
}

func (e *Engine) drainCommands() {
	for e.commandRead != e.commandWrite {
		c := e.commands[e.commandRead%uint16(len(e.commands))]
		e.commandRead++
		// A layer mask, and a pattern edit while playing, wait for the next bar line.
		if c.Tick == 0 && (c.Op == cmd.OpSetLayerMask || e.transport.Playing() && c.Pad != cmd.PatternEditNow && (c.Op == cmd.OpSetStep || c.Op == cmd.OpSetChordStep || c.Op == cmd.OpSetPatternLen || c.Op == cmd.OpSetPatternMeta)) {
			c.Tick = e.transport.NextBarLine()
		}
		if e.pendingLen == len(e.pending) {
			e.fault(FaultPendingFull)
			return
		}
		if c.Tick > 0 && c.Tick < e.transport.Tick() {
			e.emit(cmd.Message{Kind: cmd.Late, Track: c.Track, A: uint16(c.Op), Tick: c.Tick})
		}
		if c.Tick <= 0 && e.pendingLen > 0 {
			c.Tick = e.causalTick(&c)
		}
		e.pending[e.pendingLen] = c
		e.pendingLen++
		if e.faulted {
			return
		}
	}
	e.applyPending()
}

func (e *Engine) applyPending() {
	chainPhase := false
	for {
		best, priority := -1, 6
		// An edit waits while an earlier edit still waits for its tick.
		editWaiting := false
		nowTick, frameTick := e.transport.Tick(), -int64(e.renderFrame)-1
		for i := 0; i < e.pendingLen; i++ {
			t := e.pending[i].Tick
			due := t <= nowTick
			if t < 0 {
				due = t >= frameTick
			}
			if isPatternEditOp(e.pending[i].Op) {
				if !due {
					editWaiting = true
				}
				if editWaiting {
					continue
				}
			}
			if due && commandPriority(e.pending[i].Op) < priority {
				best, priority = i, commandPriority(e.pending[i].Op)
			}
		}
		if best < 0 {
			e.advanceChains()
			return
		}
		if priority > 1 && !chainPhase {
			e.advanceChains() // automatic switches precede same-tick parameter changes
			if e.faulted {
				return
			}
			chainPhase = true
		}
		c := e.pending[best]
		copy(e.pending[best:], e.pending[best+1:e.pendingLen])
		e.pendingLen--
		if c.Tick < 0 {
			c.Tick = 0
		}
		e.flushLimit = best // the edits ahead of c arrived before it
		e.apply(c)
		e.flushLimit = -1
		if e.faulted {
			return
		}
	}
}

// commandPriority orders the commands that are due together: a lower number
// applies first, and commands of one priority keep their arrival order. (A
// pattern edit still waits behind an earlier edit that is not yet due.)
func commandPriority(op cmd.Op) int {
	switch op {
	case cmd.OpNoteOff, cmd.OpStop, cmd.OpSeek, cmd.OpPlay:
		return 0
	case cmd.OpSetPhraseBars:
		// A phrase-quantized state or stinger (priority 1) reads the length, so a
		// host may send both in one render block, in either order.
		return 0
	case cmd.OpSelectPattern, cmd.OpLaunchScene, cmd.OpSetChain, cmd.OpSetState, cmd.OpTriggerStinger, cmd.OpSetSceneBinding:
		return 1
	case cmd.OpNoteOn:
		return 3
	case cmd.OpNoteExpression, cmd.OpNoteVibrato, cmd.OpBindNoteGroup:
		return 4
	case cmd.OpSetLiveGroup:
		return 5
	default:
		return 2
	}
}

func (e *Engine) apply(c cmd.Command) {
	switch c.Op {
	case cmd.OpSetTrackPosition, cmd.OpSetListenerPosition, cmd.OpSetListenerRotation:
		e.applySpatial(c)
	case cmd.OpSetState, cmd.OpTriggerStinger:
		e.applyDirector(c)
	case cmd.OpPlay:
		e.automationTick = -1
		e.transport.Play()
		if len(e.schedule) > 0 && !e.songMode {
			e.startSong()
		} else if len(e.schedule) == 0 {
			e.restoreSourceChains(e.transport.Tick())
		}
		for i := 0; i < e.tracks; i++ {
			v := &e.voices[i]
			if v.preparedClip && e.patterns[i].active < 0 {
				continue
			}
			if v.prepared != nil && v.prepared.Play() != nil {
				e.fault(FaultPreparedVoice)
				return
			}
		}
		if e.renderFrames > 0 {
			e.scheduleAll()
		}
		e.emit(cmd.Message{Kind: cmd.Playhead, Track: 0xff, Tick: e.transport.Tick()})
	case cmd.OpStop:
		for track := 0; track < e.tracks; track++ {
			if state := e.patterns[track].performed; state != nil {
				state.chase = true
			}
		}
		e.resetDirector()
		e.transport.Stop()
		e.lastBarTick = -1
		for i := 0; i < e.tracks; i++ {
			e.tapRelease(i, e.transport.Tick())
			e.noteOff(i, 0xffff)
			e.releaseLiveIdentities(i)
			e.patterns[i].playingNote = 0
			e.patterns[i].heldValid = false
		}
	case cmd.OpSeek:
		e.flushPatternEdits() // the old timeline ends here
		e.automationTick = -1
		e.resetDirector()
		e.resetClips()
		e.seekTick = int64(c.Arg0)*cmd.SeekUnit + int64(c.Arg1)
		if e.seekTransport(e.seekTick) != nil {
			e.fault(FaultSeek)
			return
		}
		e.seekSample = e.transport.Sample()
		e.lastBarTick = -1
		for i := 0; i < e.tracks; i++ {
			e.resetVoice(i)
		}
		e.resetSignalHistory()
		for i := 0; i < e.tracks; i++ {
			e.tapRelease(i, e.transport.Tick())
			e.patterns[i].playingNote = 0
			e.patterns[i].heldValid = false
			if e.patterns[i].chainLen != 0 {
				e.patterns[i].chainNext = 0
				e.patterns[i].chainRepeat = 0
				e.patterns[i].chainDue = ((e.transport.Tick() + seq.TicksPerStep - 1) / seq.TicksPerStep) * seq.TicksPerStep
				e.patterns[i].chainArmed = true
			}
		}
		if e.songMode {
			e.startSong()
		} else {
			e.restoreSourceChains(e.transport.Tick())
		}
		if e.renderFrames > 0 {
			e.scheduleAll()
		}
	case cmd.OpSetTempo:
		e.liveTempo = true
		if e.transport.QueueTempo(int64(c.Arg0)) != nil {
			e.fault(FaultTempo)
		}
	case cmd.OpSetParam:
		e.setParam(c)
	case cmd.OpDefineMacro:
		e.liveEvents = true
		e.setMacroPosition(c.Index, math.Float32frombits(c.Arg0))
	case cmd.OpSetMacro:
		e.liveEvents = true
		id := int(c.Index)
		target := math.Float32frombits(c.Arg0)
		e.macroStart[id], e.macroTarget[id] = e.macroCurrent[id], target
		e.macroRampElapsed[id], e.macroRampFrames[id] = 0, c.Arg1
		if c.Arg1 == 0 {
			e.macroCurrent[id] = target
			e.emit(cmd.Message{Kind: cmd.MacroReached, Track: uint8(id), Tick: e.transport.Tick()})
		}
	case cmd.OpSetLayers:
		e.liveEvents = true
		id := int(c.Index)
		e.macroLayerEnabled[id] = true
		e.macroLayerInitialized[id] = false
		e.macroLayerThresholds[id] = [4]uint8{}
		e.macroLayerThresholdCount[id] = 0
		thresholds := c.Arg0
		for level := range 4 {
			threshold := uint8(thresholds)
			if threshold == 0 {
				break
			}
			e.macroLayerThresholds[id][level] = threshold
			e.macroLayerThresholdCount[id]++
			thresholds >>= 8
		}
		e.macroLayerRelease[id] = uint8(c.Arg1)
		if e.macroLayerRelease[id] == 0 {
			e.macroLayerRelease[id] = 3
		}
		e.macroLayerLevel[id], e.macroLayerQuiet[id] = 0, 0
	case cmd.OpSetLayerMasks:
		id := int(c.Index & 15)
		shift := uint(c.Index>>4) * 16
		part := [4]trackMask{trackMask(uint16(c.Arg0)), trackMask(uint16(c.Arg0 >> 16)), trackMask(uint16(c.Arg1)), trackMask(uint16(c.Arg1 >> 16))}
		mask := trackMask(0xffff) << shift
		for i := range part {
			e.macroLayerMasks[id][i] = e.macroLayerMasks[id][i]&^mask | part[i]<<shift
		}
		e.macroLayerInitialized[id] = false
	case cmd.OpSetPhraseBars:
		e.liveEvents = true
		e.phraseBars = c.Arg0
	case cmd.OpNoteOn:
		if c.Arg1 == cmd.LiveIdentity {
			e.liveIdentityNote(c)
			return
		}
		if e.voices[c.Track].poly != nil {
			e.fault(cmd.FaultPolyLive)
			return
		}
		track := int(c.Track)
		note, velocity := uint8(c.Arg0), uint8(c.Arg0>>8)
		accent, slide := c.Arg0&(1<<16) != 0, c.Arg0&(1<<17) != 0
		v := &e.voices[track]
		if v.kind == VoicePiano && e.patterns[track].playingNote != 0 {
			e.releasePianoPattern(track)
		}
		if keysEnabled && v.kind == VoiceKeys && e.patterns[track].playingNote != 0 {
			e.releaseKeysPattern(track)
		}
		if proVoicesEnabled && isProVoiceKind(v.kind) && e.patterns[track].playingNote != 0 {
			e.releaseProVoicePattern(track)
		}
		if bandVoicesEnabled && isBandVoiceKind(v.kind) && e.patterns[track].playingNote != 0 && !slide {
			e.releaseBandVoicePattern(track)
		}
		e.tapRelease(track, e.transport.Tick())
		e.patterns[track].playingNote = 0
		e.patterns[track].heldValid = false
		switch v.kind {
		case VoiceAcid:
			v.acid.NoteOn(note, accent, slide, velocity)
		case VoiceGuitar:
			v.guitar.NoteOn(note, velocity, accent, slide)
		case VoiceModal:
			v.modal.NoteOn(note, velocity, slide)
		case VoiceSample:
			var err error
			v.samplerNote, err = v.sampler.NoteOn(note, velocity)
			if err != nil {
				e.fault(FaultVoiceUnsupported)
				return
			}
		case VoiceGraph:
			v.graph.NoteOn(note, velocity, slide)
			v.graphNote, v.graphHeld = note, true
		case VoicePiano:
			if v.piano.NoteOn(note, velocity) != nil {
				e.fault(FaultNoteRange)
				return
			}
		case VoiceKeys:
			if !keysEnabled || v.keys.NoteOn(note, velocity) != nil {
				e.fault(FaultNoteRange)
				return
			}
		case VoiceWavetable, VoiceGranular:
			if !proVoicesEnabled || e.noteOnProVoice(v, note, velocity, slide, accent) != nil {
				e.fault(FaultVoiceUnsupported)
				return
			}
		case VoiceBrassSection, VoiceBandChimes:
			if !bandVoicesEnabled || e.noteOnBandVoice(v, note, velocity, slide, accent) != nil {
				e.fault(FaultVoiceUnsupported)
				return
			}
		case VoiceGraphPoly:
			v.legacyPoly.NoteOn(note, velocity, slide)
		case VoicePrepared:
			if v.prepared.NoteOn(note, velocity) != nil {
				e.fault(FaultPreparedVoice)
				return
			}
		case VoiceDrums:
			if c.Index >= uint16(drum.LaneCount) {
				e.fault(FaultNoteRange)
				return
			}
			v.drums.Hit(drum.Lane(c.Index), velocity, accent)
		default:
			if proVoicesEnabled && isProVoiceKind(v.kind) {
				n := note
				if isProDrumVoiceKind(v.kind) {
					if c.Index >= uint16(drum.LaneCount) {
						e.fault(FaultNoteRange)
						return
					}
					n = uint8(c.Index)
				}
				if e.noteOnProVoice(v, n, velocity, slide, accent) != nil {
					e.fault(FaultVoiceUnsupported)
					return
				}
				break
			}
			e.fault(FaultVoiceUnsupported)
			return
		}
		if performed := e.patterns[track].performed; performed != nil && (v.kind == VoicePiano || v.kind == VoiceGraphPoly || keysEnabled && v.kind == VoiceKeys || proVoicesEnabled && isProVoiceKind(v.kind) || bandVoicesEnabled && isBandVoiceKind(v.kind)) {
			performed.live[note/64] |= uint64(1) << (note % 64)
		}
		v.expressionGroup = expression.Group{}
		v.noteIdentity, v.noteActive = c.Index, true
		e.emit(cmd.Message{Kind: cmd.NoteOn, Track: c.Track, A: uint16(note), Tick: e.transport.Tick()})
	case cmd.OpBindNoteGroup:
		e.bindLiveGroup(c)
	case cmd.OpSetLiveGroup:
		e.setGroupControls(int(c.Track), liveGroup(c.Index), expression.Controls{PitchCents: math.Float32frombits(c.Arg0), Pressure: math.Float32frombits(c.Arg1), Timbre: math.Float32frombits(c.Pad)})
	case cmd.OpNoteVibrato:
		v := &e.voices[c.Track]
		if !sampleExpressionEnabled || v.packNotes == nil {
			e.fault(FaultVoiceUnsupported)
			return
		}
		params := expression.Params{Set: true, Timbre: .5, VibratoDepthCents: math.Float32frombits(c.Arg0), VibratoRateHz: math.Float32frombits(c.Arg1)}
		if v.packNotes.setCohortExpression(liveCohort(c.Index), params) != nil {
			e.fault(FaultVoiceUnsupported)
		}
	case cmd.OpNoteExpression:
		v := &e.voices[c.Track]
		if v.kind == VoicePiano || keysEnabled && v.kind == VoiceKeys || proVoicesEnabled && isProVoiceKind(v.kind) || bandVoicesEnabled && isBandVoiceKind(v.kind) || !sampleExpressionEnabled && v.kind == VoiceSample || v.packNotes != nil {
			e.fault(FaultVoiceUnsupported)
			return
		}
		if sampleExpressionEnabled && v.sampler != nil && v.noteActive && c.Index == v.noteIdentity {
			if err := v.sampler.SetControls(v.samplerNote, math.Float32frombits(c.Arg0), math.Float32frombits(c.Arg1), math.Float32frombits(c.Pad)); err != nil {
				e.fault(FaultVoiceUnsupported)
			}
			return
		}
		if v.poly != nil || v.legacyPoly != nil || sampleExpressionEnabled && v.sampler != nil {
			e.liveIdentityExpression(c.Track, c.Index, math.Float32frombits(c.Arg0), math.Float32frombits(c.Arg1), math.Float32frombits(c.Pad))
			return
		}
		if !v.noteActive || c.Index != v.noteIdentity {
			return // stale controls must not change a newer monophonic note
		}
		pitch, pressure, timbre := math.Float32frombits(c.Arg0), math.Float32frombits(c.Arg1), math.Float32frombits(c.Pad)
		switch v.kind {
		case VoiceGraph:
			v.graph.NoteExpression(pitch, pressure, timbre)
		case VoiceAcid:
			v.acid.NoteExpression(pitch, pressure, timbre)
		}
	case cmd.OpNoteOff:
		if c.Arg1 == cmd.LiveIdentity {
			e.liveIdentityNote(c)
			return
		}
		if e.voices[c.Track].poly != nil {
			e.fault(cmd.FaultPolyLive)
			return
		}
		v := &e.voices[c.Track]
		if (v.kind == VoicePiano || keysEnabled && v.kind == VoiceKeys) && c.Index != 0xffff && (c.Index < 21 || c.Index > 108) {
			e.fault(FaultNoteRange)
			return
		}
		if v.kind != VoiceDrums && v.kind != VoicePiano && (!keysEnabled || v.kind != VoiceKeys) && (!proVoicesEnabled || !isProVoiceKind(v.kind)) && (!bandVoicesEnabled || !isBandVoiceKind(v.kind)) && c.Index != 0 && c.Index != 0xffff && (!v.noteActive || c.Index != v.noteIdentity) && !(v.kind == VoiceGraph && v.noteIdentity == 0 && c.Index >= MonoNoteOffPitchFlag && c.Index < MonoNoteOffPitchFlag+128) && v.kind != VoiceGraphPoly {
			return
		}
		if (e.voices[c.Track].kind == VoiceDrums || proVoicesEnabled && isProDrumVoiceKind(e.voices[c.Track].kind)) && c.Index >= uint16(drum.LaneCount) {
			e.fault(FaultNoteRange)
			return
		}
		index := c.Index
		if v.kind == VoiceGraph && v.noteIdentity != 0 && c.Index == v.noteIdentity {
			index = 0xffff
		}
		if index == 0xffff {
			e.tapRelease(int(c.Track), e.transport.Tick())
		}
		e.noteOff(int(c.Track), index)
		if e.voices[c.Track].kind != VoicePiano && (!keysEnabled || e.voices[c.Track].kind != VoiceKeys) && (!proVoicesEnabled || !isProVoiceKind(e.voices[c.Track].kind)) && (!bandVoicesEnabled || !isBandVoiceKind(e.voices[c.Track].kind)) || c.Index == 0xffff {
			e.patterns[c.Track].playingNote = 0
			e.patterns[c.Track].heldValid = false
		}
		e.emit(cmd.Message{Kind: cmd.NoteOff, Track: c.Track, Tick: e.transport.Tick()})
	case cmd.OpSetStep, cmd.OpSetChordStep, cmd.OpSetPatternLen, cmd.OpSetPatternMeta, cmd.OpSelectPattern:
		if c.Op == cmd.OpSelectPattern && c.Arg0 == 0 {
			e.manualPatternTick[c.Track] = e.transport.Tick()
		}
		e.applyPatternCommand(c)
	case cmd.OpSetChain:
		e.applyChainCommand(c)
	case cmd.OpLaunchScene:
		e.applySceneCommand(c)
	case cmd.OpSetSceneBinding:
		e.applySceneBindingCommand(c)
	case cmd.OpSetLayerMask:
		e.setAuthoredLayerMask(trackMask(c.Arg0) | trackMask(c.Arg1)<<32)
	case cmd.OpMeterRate:
		e.meterRate, e.stereoMeters = c.Arg0, c.Arg1&1 == 1
	default:
		e.fault(FaultUnhandledCommand) // No accepted command may be silently discarded.
	}
}

func (e *Engine) setParamMode(c cmd.Command, immediate bool) {
	id := kernel.ParamID(c.Index)
	if int(id) >= len(kernel.Params) || kernel.Params[id].ID != id || !kernel.Params[id].Live {
		e.fault(FaultParam)
		return
	}
	spec := &kernel.Params[id]
	value := math.Float32frombits(c.Arg0)
	// The same numeric gate as queue admission: a value that reaches
	// execution without passing it faults here instead of downstream.
	if kernel.ValidateParamValue(id, value) != kernel.ParamValid {
		e.fault(FaultParam)
		return
	}
	off := kernel.ParamValueOff(*spec, value)
	if modulationEnabled && e.mod.active && !e.mod.applying && spec.Scope == "track" && int(c.Track) < e.tracks {
		if t := e.mod.find(c.Track, kernel.ParamID(c.Index)); t != nil {
			t.off = off
			if !off {
				t.base = value
				value = e.modEffective(t)
			}
		}
	}
	if spec.Scope == "track" {
		if int(c.Track) >= e.tracks {
			e.fault(FaultParam)
			return
		}
		v := &e.voices[c.Track]
		if keysEnabled && isKeysControl(kernel.ParamID(c.Index)) {
			e.setKeysControl(v, kernel.ParamID(c.Index), value, immediate)
			return
		}
		if isLiveParam(kernel.ParamID(c.Index)) {
			e.setLiveParam(v, kernel.ParamID(c.Index), value, immediate)
			return
		}
		switch kernel.ParamID(c.Index) {
		case kernel.ParamChorusRate, kernel.ParamChorusDepth, kernel.ParamChorusSpread, kernel.ParamChorusMix:
			if !chorusEnabled || v.chain.setChorusParam(kernel.ParamID(c.Index), value, immediate) != nil {
				e.fault(FaultParam)
			}
		case kernel.ParamAmpDrive, kernel.ParamAmpTone, kernel.ParamAmpOutput:
			if v.chain.setAmpParam(kernel.ParamID(c.Index), value, immediate) != nil {
				e.fault(FaultParam)
			}
		case kernel.ParamTrackEqFrequency, kernel.ParamTrackEqQ, kernel.ParamTrackEqGain:
			if !serialChainLiveEnabled || v.chain.setEQParam(kernel.ParamID(c.Index), value) != nil {
				e.fault(FaultParam)
			}
		case kernel.ParamTrackDriveGain, kernel.ParamTrackDriveTone, kernel.ParamTrackDriveMix:
			if !serialChainLiveEnabled || v.chain.setDriveParam(kernel.ParamID(c.Index), value, immediate) != nil {
				e.fault(FaultParam)
			}
		case kernel.ParamMixGain:
			positioned := &e.spatial.tracks[c.Track]
			positioned.target = e.gainLinear(c.Track, value)
			if off {
				positioned.target = 0
			}
			if immediate {
				positioned.gain = positioned.target
			}
			v.gainDB = value
			v.sourceOff = off
			if modulationEnabled && e.mod.applying {
				// A routed gain changes sound, not the authored layer mask.
				// Batch the mix rebuild with any routed pan for this track.
				e.mod.mixDirty |= uint64(1) << c.Track
				break
			}
			if off {
				e.layerAuthored &^= 1 << c.Track
			} else {
				e.layerAuthored |= 1 << c.Track
			}
			e.composeLayerMask()
			if off {
				v.targetMix = mix.Track{}
			} else {
				v.targetMix = e.trackMix(c.Track, v.gainDB, v.pan)
			}
			if immediate {
				v.mix = v.targetMix
			}
		case kernel.ParamMixPan:
			v.pan = value
			if modulationEnabled && e.mod.applying {
				e.mod.mixDirty |= uint64(1) << c.Track
				break
			}
			if v.sourceOff {
				v.targetMix = mix.Track{}
			} else {
				v.targetMix = e.trackMix(c.Track, v.gainDB, v.pan)
			}
			if immediate {
				v.mix = v.targetMix
			}
		case kernel.ParamMixSendA:
			v.targetSendA = value
			if immediate {
				v.sendA = value
			}
		case kernel.ParamMixSendB:
			v.targetSendB = value
			if immediate {
				v.sendB = value
			}
		case kernel.ParamMixMute:
			v.muted = value == 1
			e.updateMuteTargets()
		case kernel.ParamMixSolo:
			if v.soloed != (value == 1) {
				v.soloed = value == 1
				if v.soloed {
					e.soloCount++
				} else {
					e.soloCount--
				}
				e.updateMuteTargets()
			}
		case kernel.ParamPianoSustain:
			if keysEnabled && v.kind == VoiceKeys {
				if v.keys.SetSustain(value) != nil {
					e.fault(FaultParam)
					return
				}
			} else if v.kind == VoiceModal {
				if v.modal.SetSustain(value) != nil {
					e.fault(FaultParam)
					return
				}
			} else if v.kind != VoicePiano || v.piano.SetSustain(value) != nil {
				e.fault(FaultParam)
				return
			}
			v.pianoSustain = value
		case kernel.ParamGuitarBend, kernel.ParamGuitarVibrato, kernel.ParamGuitarBrightness, kernel.ParamGuitarDamping, kernel.ParamGuitarPickup, kernel.ParamGuitarDrive:
			if v.kind != VoiceGuitar || v.guitar == nil {
				e.fault(FaultParam)
				return
			}
			var setErr error
			if immediate {
				setErr = v.guitar.SetParamImmediate(kernel.ParamID(c.Index), float64(value))
			} else {
				setErr = v.guitar.SetParam(kernel.ParamID(c.Index), float64(value))
			}
			if setErr != nil {
				e.fault(FaultParam)
			}
		case kernel.ParamAcidCutoff, kernel.ParamAcidReso, kernel.ParamAcidEnvmod, kernel.ParamAcidDecay, kernel.ParamAcidAccent:
			if v.kind != VoiceAcid || v.acid == nil {
				e.fault(FaultParam)
				return
			}
			params := v.acidTarget
			switch kernel.ParamID(c.Index) {
			case kernel.ParamAcidCutoff:
				params.Cutoff = float64(value)
			case kernel.ParamAcidReso:
				params.Resonance = float64(value)
			case kernel.ParamAcidEnvmod:
				params.EnvMod = float64(value)
			case kernel.ParamAcidDecay:
				params.Decay = float64(value) / 1000
			case kernel.ParamAcidAccent:
				params.Accent = float64(value)
			}
			v.acidTarget = params
			var setErr error
			if immediate {
				setErr = v.acid.SetParams(params)
			} else {
				setErr = v.acid.SetParamsTarget(params, float64(e.paramAlpha[c.Index]))
			}
			if setErr != nil {
				e.fault(FaultParam)
			}
		default:
			if insertParamsEnabled && e.setInsertParam(int(c.Track), kernel.ParamID(c.Index), value, immediate) {
				return
			}
			if proVoicesEnabled && isProVoiceParam(kernel.ParamID(c.Index)) {
				if !e.setProVoiceParam(v, kernel.ParamID(c.Index), value, immediate, e.paramAlpha[c.Index]) {
					e.fault(FaultParam)
				}
				return
			}
			lane, control, drumParameter := drumParamControl(kernel.ParamID(c.Index))
			if !drumParameter || v.kind != VoiceDrums || v.drums == nil {
				e.fault(FaultParam)
				return
			}
			params := drumParamValue(v.drumTargets[lane], control, value, off)
			v.drumTargets[lane] = params
			var setErr error
			if immediate {
				setErr = v.drums.SetParams(lane, params)
			} else {
				setErr = v.drums.SetParamsTarget(lane, params, float64(e.paramAlpha[c.Index]))
			}
			if setErr != nil {
				e.fault(FaultParam)
			}
		}
		return
	}
	if groupBusesEnabled && spec.Scope == "bus" {
		e.setGroupBusParam(c, id, value, off, immediate)
		return
	}
	// The master scope: the master level moves the master gain. Native only;
	// a core build reaches setGlobalParam, which faults on it.
	if masterLevelEnabled && spec.Scope == "master" {
		e.setMasterParam(c, id, value, off, immediate)
		return
	}
	if c.Track != 0xff {
		e.fault(FaultParam)
		return
	}
	e.setGlobalParam(kernel.ParamID(c.Index), value)
}

type drumParamField uint8

const (
	drumTune drumParamField = iota
	drumDecay
	drumLevel
	drumPan
)

func drumParamControl(id kernel.ParamID) (drum.Lane, drumParamField, bool) {
	switch id {
	case kernel.ParamDrumBdTune:
		return drum.BD, drumTune, true
	case kernel.ParamDrumBdDecay:
		return drum.BD, drumDecay, true
	case kernel.ParamDrumBdLevel:
		return drum.BD, drumLevel, true
	case kernel.ParamDrumBdPan:
		return drum.BD, drumPan, true
	case kernel.ParamDrumSdTune:
		return drum.SD, drumTune, true
	case kernel.ParamDrumSdDecay:
		return drum.SD, drumDecay, true
	case kernel.ParamDrumSdLevel:
		return drum.SD, drumLevel, true
	case kernel.ParamDrumSdPan:
		return drum.SD, drumPan, true
	case kernel.ParamDrumChTune:
		return drum.CH, drumTune, true
	case kernel.ParamDrumChDecay:
		return drum.CH, drumDecay, true
	case kernel.ParamDrumChLevel:
		return drum.CH, drumLevel, true
	case kernel.ParamDrumChPan:
		return drum.CH, drumPan, true
	case kernel.ParamDrumOhTune:
		return drum.OH, drumTune, true
	case kernel.ParamDrumOhDecay:
		return drum.OH, drumDecay, true
	case kernel.ParamDrumOhLevel:
		return drum.OH, drumLevel, true
	case kernel.ParamDrumOhPan:
		return drum.OH, drumPan, true
	case kernel.ParamDrumCpTune:
		return drum.CP, drumTune, true
	case kernel.ParamDrumCpDecay:
		return drum.CP, drumDecay, true
	case kernel.ParamDrumCpLevel:
		return drum.CP, drumLevel, true
	case kernel.ParamDrumCpPan:
		return drum.CP, drumPan, true
	case kernel.ParamDrumRsTune:
		return drum.RS, drumTune, true
	case kernel.ParamDrumRsDecay:
		return drum.RS, drumDecay, true
	case kernel.ParamDrumRsLevel:
		return drum.RS, drumLevel, true
	case kernel.ParamDrumRsPan:
		return drum.RS, drumPan, true
	case kernel.ParamDrumLtTune:
		return drum.LT, drumTune, true
	case kernel.ParamDrumLtDecay:
		return drum.LT, drumDecay, true
	case kernel.ParamDrumLtLevel:
		return drum.LT, drumLevel, true
	case kernel.ParamDrumLtPan:
		return drum.LT, drumPan, true
	case kernel.ParamDrumMtTune:
		return drum.MT, drumTune, true
	case kernel.ParamDrumMtDecay:
		return drum.MT, drumDecay, true
	case kernel.ParamDrumMtLevel:
		return drum.MT, drumLevel, true
	case kernel.ParamDrumMtPan:
		return drum.MT, drumPan, true
	case kernel.ParamDrumHtTune:
		return drum.HT, drumTune, true
	case kernel.ParamDrumHtDecay:
		return drum.HT, drumDecay, true
	case kernel.ParamDrumHtLevel:
		return drum.HT, drumLevel, true
	case kernel.ParamDrumHtPan:
		return drum.HT, drumPan, true
	case kernel.ParamDrumCbTune:
		return drum.CB, drumTune, true
	case kernel.ParamDrumCbDecay:
		return drum.CB, drumDecay, true
	case kernel.ParamDrumCbLevel:
		return drum.CB, drumLevel, true
	case kernel.ParamDrumCbPan:
		return drum.CB, drumPan, true
	case kernel.ParamDrumCyTune:
		return drum.CY, drumTune, true
	case kernel.ParamDrumCyDecay:
		return drum.CY, drumDecay, true
	case kernel.ParamDrumCyLevel:
		return drum.CY, drumLevel, true
	case kernel.ParamDrumCyPan:
		return drum.CY, drumPan, true
	default:
		return 0, 0, false
	}
}

func (e *Engine) updateMuteTargets() {
	for track := 0; track < e.tracks; track++ {
		v := &e.voices[track]
		v.muteTarget = 1
		if v.muted || e.soloCount > 0 && !v.soloed {
			v.muteTarget = 0
		}
	}
}

func (e *Engine) setDelayDivision(division fx.DelayDivision) {
	if tapeEnabled && e.tapeA != nil {
		params := e.tapeA.Params()
		params.Division, params.TimeMs = division, 0
		if e.tapeA.SetParams(params) != nil {
			e.fault(FaultParam)
		}
		return
	}
	if e.delayA == nil {
		e.fault(FaultParam)
		return
	}
	params := e.delayA.Params()
	params.Division, params.TimeMs = division, 0
	if e.delayA.SetParams(params) != nil {
		e.fault(FaultParam)
	}
}

// echoHighpassHz reads an echo high-pass control: minus infinity is off,
// which the echo takes as a cutoff of 0.
func echoHighpassHz(value float32) float64 {
	if math.IsInf(float64(value), -1) {
		return 0
	}
	return float64(value)
}

func (e *Engine) setGlobalParam(id kernel.ParamID, value float32) {
	if !fx.EchoHighpassEnabled && (id == kernel.ParamFxDelayHighpass || id == kernel.ParamFxTapeHighpass) {
		e.fault(FaultParam)
		return
	}
	switch id {
	case kernel.ParamFxDriveGain, kernel.ParamFxDriveTone, kernel.ParamFxDriveMix:
		for track := 0; track < e.tracks; track++ {
			drive := e.voices[track].insert
			if drive == nil {
				continue
			}
			params := drive.Params()
			switch id {
			case kernel.ParamFxDriveGain:
				params.GainDB = float64(value)
			case kernel.ParamFxDriveTone:
				params.ToneHz = float64(value)
			case kernel.ParamFxDriveMix:
				params.Mix = float64(value)
			}
			if drive.SetParams(params) != nil {
				e.fault(FaultParam)
				return
			}
		}
	case kernel.ParamFxDelayTime, kernel.ParamFxDelayFeedback, kernel.ParamFxDelayDamp, kernel.ParamFxDelayPingpong, kernel.ParamFxDelayWidth, kernel.ParamFxDelayMix, kernel.ParamFxDelayHighpass:
		if e.delayA != nil {
			params := e.delayA.Params()
			switch id {
			case kernel.ParamFxDelayHighpass:
				if fx.EchoHighpassEnabled {
					params.HighpassHz = echoHighpassHz(value)
				}
			case kernel.ParamFxDelayTime:
				params.Division, params.TimeMs = fx.FreeDelay, float64(value)
			case kernel.ParamFxDelayFeedback:
				params.Feedback = float64(value)
			case kernel.ParamFxDelayDamp:
				params.DampHz = float64(value)
			case kernel.ParamFxDelayPingpong:
				params.PingPong = value == 1
			case kernel.ParamFxDelayWidth:
				params.Width = float64(value)
			case kernel.ParamFxDelayMix:
				params.Mix = float64(value)
			}
			if e.delayA.SetParams(params) != nil {
				e.fault(FaultParam)
				return
			}
		}
	case kernel.ParamFxTapeTime, kernel.ParamFxTapeFeedback, kernel.ParamFxTapeWow, kernel.ParamFxTapeFlutter, kernel.ParamFxTapeSaturation, kernel.ParamFxTapeDamp, kernel.ParamFxTapeHighpass:
		if tapeEnabled && e.tapeA != nil {
			params := e.tapeA.Params()
			switch id {
			case kernel.ParamFxTapeHighpass:
				if fx.EchoHighpassEnabled {
					params.HighpassHz = echoHighpassHz(value)
				}
			case kernel.ParamFxTapeTime:
				params.Division, params.TimeMs = fx.FreeDelay, float64(value)
			case kernel.ParamFxTapeFeedback:
				params.Feedback = float64(value)
			case kernel.ParamFxTapeWow:
				params.Wow = float64(value)
			case kernel.ParamFxTapeFlutter:
				params.Flutter = float64(value)
			case kernel.ParamFxTapeSaturation:
				params.Saturation = float64(value)
			case kernel.ParamFxTapeDamp:
				params.DampHz = float64(value)
			}
			if e.tapeA.SetParams(params) != nil {
				e.fault(FaultParam)
				return
			}
		}
	case kernel.ParamFxReverbSize, kernel.ParamFxReverbDecay, kernel.ParamFxReverbDamp, kernel.ParamFxReverbHighpass, kernel.ParamFxReverbPredelay, kernel.ParamFxReverbMix:
		if e.reverbB != nil {
			params := e.reverbB.Params()
			switch id {
			case kernel.ParamFxReverbSize:
				params.Size = float64(value)
			case kernel.ParamFxReverbDecay:
				params.DecaySec = float64(value) / 1000
			case kernel.ParamFxReverbDamp:
				params.DampHz = float64(value)
			case kernel.ParamFxReverbHighpass:
				params.HighpassHz = float64(value)
			case kernel.ParamFxReverbPredelay:
				params.PredelayMs = float64(value)
			case kernel.ParamFxReverbMix:
				params.Mix = float64(value)
			}
			if e.reverbB.SetParams(params) != nil {
				e.fault(FaultParam)
				return
			}
		}
	case kernel.ParamFxCompThreshold, kernel.ParamFxCompRatio, kernel.ParamFxCompKnee, kernel.ParamFxCompAttack, kernel.ParamFxCompRelease, kernel.ParamFxCompMakeup, kernel.ParamFxCompMix:
		if e.compMusic != nil {
			params := e.compMusic.Params()
			switch id {
			case kernel.ParamFxCompThreshold:
				params.Threshold = float64(value)
			case kernel.ParamFxCompRatio:
				params.Ratio = float64(value)
			case kernel.ParamFxCompKnee:
				params.Knee = float64(value)
			case kernel.ParamFxCompAttack:
				params.AttackMs = float64(value)
			case kernel.ParamFxCompRelease:
				params.ReleaseMs = float64(value)
			case kernel.ParamFxCompMakeup:
				params.MakeupAuto, params.MakeupDB = false, float64(value)
			case kernel.ParamFxCompMix:
				params.Mix = float64(value)
			}
			if e.compMusic.SetParams(params) != nil {
				e.fault(FaultParam)
				return
			}
		}
	default:
		e.fault(FaultParam)
		return
	}
}

func (e *Engine) noteOff(track int, lane uint16) {
	v := &e.voices[track]
	if performed := e.patterns[track].performed; performed != nil {
		if lane == 0xffff {
			e.releasePerformed(track, e.transport.Tick())
			performed.live = [2]uint64{}
		} else if lane < 128 && (v.kind == VoicePiano || v.kind == VoiceGraphPoly || keysEnabled && v.kind == VoiceKeys || proVoicesEnabled && isProVoiceKind(v.kind) || bandVoicesEnabled && isBandVoiceKind(v.kind)) {
			performed.live[lane/64] &^= uint64(1) << (lane % 64)
			if performed.gates[lane].id != 0 {
				return // a live key release cannot end an independently held performance gate
			}
		}
	}
	v.noteActive = false
	switch v.kind {
	case VoiceAcid:
		v.acid.NoteOff()
	case VoiceGuitar:
		v.guitar.NoteOff()
	case VoiceModal:
		v.modal.NoteOff()
	case VoiceSample:
		v.sampler.NoteOffAll()
	case VoiceGraph:
		if v.poly != nil {
			v.poly.ReleaseSequenced()
		} else {
			pitchSpecific := lane >= MonoNoteOffPitchFlag && lane < MonoNoteOffPitchFlag+128
			if !pitchSpecific || v.graphHeld && v.graphNote == uint8(lane&127) {
				v.graph.NoteOff()
				v.graphHeld = false
			}
		}
	case VoicePiano:
		if lane == 0xffff {
			v.piano.AllNotesOff()
		} else {
			v.piano.NoteOff(uint8(lane))
		}
	case VoiceKeys:
		if keysEnabled {
			if lane == 0xffff {
				v.keys.AllNotesOff()
			} else {
				v.keys.NoteOff(uint8(lane))
			}
		}
	case VoiceWavetable, VoiceGranular:
		if proVoicesEnabled {
			e.noteOffProVoice(v, lane)
		}
	case VoiceBrassSection, VoiceBandChimes:
		if bandVoicesEnabled {
			e.noteOffBandVoice(v, lane)
		}
	case VoiceGraphPoly:
		if lane < 128 {
			v.legacyPoly.NoteOffNote(uint8(lane))
		} else {
			v.legacyPoly.ReleaseSequenced()
		}
	case VoicePrepared:
		v.prepared.NoteOff()
	case VoiceDrums:
		if lane < uint16(drum.LaneCount) {
			v.drums.NoteOff(drum.Lane(lane))
		} else {
			v.drums.ReleaseAll()
		}
	default:
		if proVoicesEnabled && isProVoiceKind(v.kind) {
			e.noteOffProVoice(v, lane)
		}
	}
}

func (e *Engine) resetVoice(track int) {
	e.releasePerformed(track, e.transport.Tick())
	if performed := e.patterns[track].performed; performed != nil {
		performed.live = [2]uint64{}
		performed.chase = true
	}
	v := &e.voices[track]
	v.noteActive = false
	v.expressionGroup = expression.Group{}
	if v.chain != nil {
		v.chain.Reset()
	}
	if v.insert != nil {
		v.insert.Reset()
	}
	if v.align != nil {
		v.align.Reset()
	}
	switch v.kind {
	case VoiceAcid:
		v.acid.Reset()
	case VoiceGuitar:
		v.guitar.Reset()
	case VoiceModal:
		v.modal.Reset()
		_ = v.modal.SetSustain(v.pianoSustain)
	case VoiceSample:
		v.sampler.Reset()
	case VoiceGraph:
		if v.poly != nil {
			v.poly.Reset()
		} else {
			v.graph.Reset()
		}
		v.graphHeld = false
	case VoiceGraphPoly:
		v.legacyPoly.Reset()
	case VoicePrepared:
		v.prepared.Reset()
	case VoicePiano:
		v.piano.Reset()
		_ = v.piano.SetSustain(v.pianoSustain)
	case VoiceKeys:
		if keysEnabled {
			v.keys.Reset()
			_ = v.keys.SetSustain(v.pianoSustain)
		}
	case VoiceWavetable, VoiceGranular:
		if proVoicesEnabled {
			e.resetProVoice(v)
		}
	case VoiceBrassSection, VoiceBandChimes:
		if bandVoicesEnabled {
			e.resetBandVoice(v)
		}
	case VoiceDrums:
		v.drums.Reset()
	default:
		if proVoicesEnabled && isProVoiceKind(v.kind) {
			e.resetProVoice(v)
		}
	}
}

func (e *Engine) emit(message cmd.Message) {
	messages := e.messageStorage()
	mask := uint32(len(messages) - 1)
	if message.Kind == cmd.Playhead {
		for i := e.messageRead; i != e.messageWrite; i++ {
			if messages[i&mask].Kind != cmd.Playhead {
				continue
			}
			for j := i; j != e.messageWrite-1; j++ {
				messages[j&mask] = messages[(j+1)&mask]
			}
			e.messageWrite--
			break
		}
	}
	if e.messageWrite-e.messageRead >= uint32(len(messages)) {
		if message.Kind == cmd.Meter {
			return
		}
		for i := e.messageRead; i != e.messageWrite; i++ {
			if messages[i&mask].Kind != cmd.Meter {
				continue
			}
			for j := i; j != e.messageWrite-1; j++ {
				messages[j&mask] = messages[(j+1)&mask]
			}
			e.messageWrite--
			break
		}
		if e.messageWrite-e.messageRead >= uint32(len(messages)) {
			if e.overflowLen == 0 {
				e.overflowMessages[0] = message
				e.overflowLen = 1
				if message.Kind != cmd.Fault {
					e.overflowMessages[1] = cmd.Message{Kind: cmd.Fault, Track: 0xff, A: FaultMessageOverflow, Tick: e.transport.Tick()}
					e.overflowLen = 2
				}
			}
			e.faulted = true
			e.transport.Stop()
			// A failed native worker may still own its source and inserts.
			if e.parallelQuiescent() {
				for track := 0; track < e.tracks; track++ {
					e.resetVoice(track)
				}
			}
			e.limiter.Reset()
			if e.delayA != nil {
				e.delayA.Reset()
			}
			if tapeEnabled && e.tapeA != nil {
				e.tapeA.Reset()
			}
			if e.reverbB != nil {
				e.reverbB.Reset()
			}
			if returnsEnabled {
				e.resetExtraReturns()
			}
			if groupBusesEnabled {
				e.resetGroupBuses()
			}
			if e.compMusic != nil {
				e.compMusic.Reset()
			}
			return
		}
	}
	messages[e.messageWrite&mask] = message
	e.messageWrite++
}

func (e *Engine) fault(code uint16) {
	if e.faulted {
		return
	}
	e.faulted = true
	e.renderFrames = 0
	e.transport.Stop()
	// Timeout/panic recovery must not reset a source still owned by a worker.
	// Retired jobs retain ownership until host Close joins them.
	if e.parallelQuiescent() {
		for i := 0; i < e.tracks; i++ {
			e.resetVoice(i)
		}
	}
	e.limiter.Reset()
	if e.delayA != nil {
		e.delayA.Reset()
	}
	if tapeEnabled && e.tapeA != nil {
		e.tapeA.Reset()
	}
	if e.reverbB != nil {
		e.reverbB.Reset()
	}
	if returnsEnabled {
		e.resetExtraReturns()
	}
	if groupBusesEnabled {
		e.resetGroupBuses()
	}
	if e.compMusic != nil {
		e.compMusic.Reset()
	}
	e.emit(cmd.Message{Kind: cmd.Fault, Track: 0xff, A: code, Tick: e.transport.Tick()})
}
