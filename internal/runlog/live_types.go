package runlog

// Schemas and files of the live lines (design sections 2.3 to 2.5).
const (
	HealthSchema      = "cicada.health.v1"
	GlitchSchema      = "cicada.glitch.v1"
	LiveSessionSchema = "cicada.session.v1"
	LiveFile          = "live.jsonl"
	GlitchesSchema    = "cicada.log.glitches.v1"
)

// Counters are cumulative or windowed counts of the live engine (section
// 2.3). In a health line they are the change over the window.
type Counters struct {
	Blocks               uint64 `json:"blocks"`
	Overloads            uint64 `json:"overloads"`
	LateCommands         uint64 `json:"late_commands"`
	Callbacks            uint64 `json:"callbacks"`
	Dropouts             uint64 `json:"dropouts"`
	DeviceLate           uint64 `json:"device_late"`
	Underruns            uint64 `json:"underruns"`
	StreamMissingFrames  uint64 `json:"stream_missing_frames"`
	DroppedNotifications uint64 `json:"dropped_notifications"`
}

// LoadStats summarizes the engine load, as a fraction of the block's play
// time: 1.0 is the whole budget.
type LoadStats struct {
	Mean Num `json:"mean"`
	P99  Num `json:"p99"`
	Max  Num `json:"max"`
}

// GCStats comes from runtime/metrics.
type GCStats struct {
	Cycles     uint64 `json:"cycles"`
	PauseMaxMS Num    `json:"pause_max_ms"`
}

// HealthPosition is where the playhead was at the end of the window.
type HealthPosition struct {
	Bar        int `json:"bar"`
	Beat       int `json:"beat"`
	TempoMilli int `json:"tempo_milli"`
}

// Health is cicada.health.v1: one line per 10 s of playback. The caller
// fills everything but Schema, At and Session; At may be left empty.
type Health struct {
	Schema string `json:"schema"`
	// At is the start of the window: the time of the line minus window_s.
	At      string `json:"at"`
	Session string `json:"session"`
	// LiveID names the Live that wrote the line, so two runs under one
	// session id stay apart.
	LiveID  string         `json:"live_id"`
	WindowS Num            `json:"window_s"`
	Pos     HealthPosition `json:"position"`
	Load    LoadStats      `json:"load"`
	Counters
	CallbackMaxUS Num     `json:"callback_max_us"`
	GC            GCStats `json:"gc"`
	// Device is optional: the caller may set it, and nothing requires it.
	Device *Device `json:"device,omitempty"`
	// DroppedLines counts the live lines dropped since the last health line
	// because the writer was behind.
	DroppedLines uint64 `json:"dropped_lines,omitempty"`
}

// Device describes the audio device. It holds no device name: nothing here
// identifies the user's hardware.
type Device struct {
	// Backend is the audio library (for example "tymbal").
	Backend string `json:"backend"`
	// Host is the audio API the backend runs on (for example "pipewire"),
	// never the name of a device.
	Host                  string `json:"host"`
	SampleRate            int    `json:"sample_rate"`
	PeriodFrames          int    `json:"period_frames"`
	RequestedPeriodFrames int    `json:"requested_period_frames"`
	OutputLatencyMS       Num    `json:"output_latency_ms"`
	AudioPriority         string `json:"audio_priority"`
}

// GlitchPosition is where the playhead was.
type GlitchPosition struct {
	Bar         int   `json:"bar"`
	Beat        int   `json:"beat"`
	Tick        int   `json:"tick"`
	SampleFrame int64 `json:"sample_frame"`
}

// Late describes a late command.
type Late struct {
	Track     string `json:"track"`
	Op        string `json:"op"`
	TicksLate int    `json:"ticks_late"`
}

// Recent is a transport event of the last 2 s.
type Recent struct {
	AgoMS  Num    `json:"ago_ms"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// Glitch is cicada.glitch.v1. The caller fills everything but Schema, ID, At
// and Session; Score is the session's score when nil.
type Glitch struct {
	Schema     string         `json:"schema"`
	ID         string         `json:"id"`
	At         string         `json:"at"`
	Session    string         `json:"session"`
	LiveID     string         `json:"live_id"`
	Source     string         `json:"source"`
	Count      int            `json:"count"`
	Score      *Score         `json:"score"`
	Pos        GlitchPosition `json:"position"`
	TempoMilli int            `json:"tempo_milli"`
	Device     Device         `json:"device"`
	Tracks     int            `json:"tracks"`
	LoadBefore []Num          `json:"load_before"`
	LoadAt     Num            `json:"load_at"`
	Late       *Late          `json:"late,omitempty"`
	Recent     []Recent       `json:"recent"`
	GC         GCStats        `json:"gc"`
}

// Totals are the session's sums of every counter of section 2.3.
type Totals struct {
	Counters
	CallbackMaxUS Num     `json:"callback_max_us"`
	GC            GCStats `json:"gc"`
}

// Route is one slow route of a Studio session.
type Route struct {
	Route string `json:"route"`
	MS    Num    `json:"ms"`
}

// Requests counts the HTTP requests of a Studio session.
type Requests struct {
	Count   int     `json:"count"`
	Errors  int     `json:"errors"`
	Slowest []Route `json:"slowest"`
}

// SessionEnd is what the watcher gives End.
type SessionEnd struct {
	DurationS    Num
	PlayS        Num
	Totals       Totals
	Glitches     int
	Load         LoadStats
	EditsWritten int
	Requests     Requests
	// Exit is "clean", "signal" or "error".
	Exit string
}

// LiveSession is cicada.session.v1: a start line and an end line. The
// fields after Device are only in the end line.
type LiveSession struct {
	Schema  string `json:"schema"`
	ID      string `json:"id"`
	At      string `json:"at"`
	Session string `json:"session"`
	LiveID  string `json:"live_id"`
	Actor   string `json:"actor"`
	Binary  Binary `json:"binary"`
	Phase   string `json:"phase"` // "start" or "end"
	Kind    string `json:"kind"`  // "studio" or "play"
	Score   *Score `json:"score"`
	Device  Device `json:"device"`

	DurationS    *Num       `json:"duration_s,omitempty"`
	PlayS        *Num       `json:"play_s,omitempty"`
	Totals       *Totals    `json:"totals,omitempty"`
	Glitches     *int       `json:"glitches,omitempty"`
	Load         *LoadStats `json:"load,omitempty"`
	EditsWritten *int       `json:"edits_written,omitempty"`
	Requests     *Requests  `json:"requests,omitempty"`
	Exit         string     `json:"exit,omitempty"`
	// DroppedLines counts the live lines dropped since the last health line.
	DroppedLines uint64 `json:"dropped_lines,omitempty"`
}

func (g *Glitch) normalize() {
	if g.LoadBefore == nil {
		g.LoadBefore = []Num{}
	}
	if g.Recent == nil {
		g.Recent = []Recent{}
	}
}

func (r *Requests) normalize() {
	if r.Slowest == nil {
		r.Slowest = []Route{}
	}
}
