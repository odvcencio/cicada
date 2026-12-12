package project

import (
	"fmt"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
)

const convolutionInsertTail = "pattern p acid { 1 }\nscene m { t = p }\nsong { m }\n"

func TestConvolutionInsertCompilesOnATrackAndABus(t *testing.T) {
	source := `cicada 2
fx room convolution { preset = room mix = 0.4 partition = 256frames }
fx hall convolution { preset = hall }
bus verb { insert = hall }
track lead acid { insert = room out = verb }
pattern phrase acid { 1 . 3 . }
scene main { lead = phrase }
song { main }
`
	cfg, err := CompileEngine(masterProject(t, source), 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	stage := cfg.Track[0].InsertChain[0]
	if stage.Kind != engine.TrackEffectConvolution || stage.Convolution == nil ||
		*stage.Convolution != (engine.ConvolutionInsertParams{Preset: "room", Mix: .4, Partition: 256}) {
		t.Fatalf("track stage = %+v", stage)
	}
	if len(cfg.GroupBuses) != 1 {
		t.Fatalf("buses = %+v", cfg.GroupBuses)
	}
	bus := cfg.GroupBuses[0].InsertChain[0]
	if bus.Kind != engine.TrackEffectConvolution || *bus.Convolution != (engine.ConvolutionInsertParams{Preset: "hall", Mix: .15, Partition: 128}) {
		t.Fatalf("bus stage = %+v (want the master's defaults: mix 0.15, partition 128)", bus)
	}
	// The engine takes the config and reports the partition as latency.
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if got := e.TrackLatencyFrames(); got != 384 {
		t.Fatalf("track latency = %d, want 384 (256 on the track, 128 on the bus)", got)
	}
}

func TestConvolutionInsertRefusals(t *testing.T) {
	asset := "asset ir \"ir.wav\" { sha256 = \"" + strings.Repeat("0", 64) + "\" format = wav frames = 32 rate = 48000Hz channels = 1 }\n"
	for _, tc := range []struct{ name, source, want string }{
		{"asset", "cicada 2\n" + asset + "fx e convolution { asset = ir }\ntrack t acid { insert = e }\n" + convolutionInsertTail, "takes a preset; an impulse response from an asset works on the master"},
		{"asset on a bus", "cicada 2\n" + asset + "fx e convolution { asset = ir }\nbus b { insert = e }\ntrack t acid { out = b }\n" + convolutionInsertTail, "takes a preset"},
		{"neither", "cicada 2\nfx e convolution {}\ntrack t acid { insert = e }\n" + convolutionInsertTail, "requires an asset or preset"},
		{"mix", "cicada 2\nfx e convolution { preset = hall mix = 1.5 }\ntrack t acid { insert = e }\n" + convolutionInsertTail, "mix must be 0 to 1"},
		{"partition", "cicada 2\nfx e convolution { preset = hall partition = 100frames }\ntrack t acid { insert = e }\n" + convolutionInsertTail, "partition"},
		{"unplaced", "cicada 2\nfx e convolution { preset = hall }\ntrack t acid {}\n" + convolutionInsertTail, "must be inserted"},
		{"music bus", "cicada 2\nfx e convolution { preset = hall }\nbus music { insert = e }\ntrack t acid {}\n" + convolutionInsertTail, "music bus insert of convolution is not implemented"},
	} {
		if got := validateText(t, tc.source); !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want it to contain %q", tc.name, got, tc.want)
		}
	}
	// The master still takes a preset, and still takes an asset.
	if got := validateText(t, "cicada 2\nfx e convolution { preset = hall }\nmaster { insert = e }\ntrack t acid {}\n"+convolutionInsertTail); got != "" {
		t.Errorf("master preset refused: %s", got)
	}
}

// A project holds four convolution inserts outside the master and refuses a
// fifth, and the refusal names the limit.
func TestConvolutionInsertLimitIsFour(t *testing.T) {
	build := func(n int) string {
		var b strings.Builder
		b.WriteString("cicada 2\nfx e convolution { preset = plate }\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "track t%d acid { insert = e }\n", i)
		}
		b.WriteString("pattern p acid { 1 }\nscene m { t0 = p }\nsong { m }\n")
		return b.String()
	}
	if got := validateText(t, build(4)); got != "" {
		t.Fatalf("four inserts refused: %s", got)
	}
	got := validateText(t, build(5))
	if !strings.Contains(got, "at most 4 convolution inserts") {
		t.Fatalf("five inserts: got %q, want a refusal that names the limit of 4", got)
	}
}

// convolutionPathScore writes a score with a bass track that carries the
// given inserts and a plain beat track. bus, when set, is the bass track's out
// bus and carries busInserts.
func convolutionPathScore(partitions []string, bus string, busInserts []string) string {
	var b strings.Builder
	b.WriteString("cicada 2\ntempo 120\n")
	names := func(prefix string, parts []string) string {
		var ids []string
		for i, part := range parts {
			id := fmt.Sprintf("%s%d", prefix, i+1)
			fmt.Fprintf(&b, "fx %s convolution { preset = room mix = 0.3 partition = %sframes }\n", id, part)
			ids = append(ids, id)
		}
		return strings.Join(ids, " -> ")
	}
	trackInserts := names("h", partitions)
	busChain := names("b", busInserts)
	out := ""
	if bus != "" {
		fmt.Fprintf(&b, "bus %s { insert = %s }\n", bus, busChain)
		out = " out = " + bus
	}
	fmt.Fprintf(&b, "track bass acid { insert = %s%s }\ntrack beat drums {}\n", trackInserts, out)
	b.WriteString("pattern riff { 1 . . . }\npattern beat-a drums { bd: x... }\nscene main { bass = riff beat = beat-a }\nsong { main }\n")
	return b.String()
}

func TestConvolutionInsertsPastTheAlignmentLimitAreRefused(t *testing.T) {
	// Three 2048-frame inserts on one track: 6144 frames, and the plain track
	// would need a 6144-frame delay, where the engine allows 4096.
	got := validateText(t, convolutionPathScore([]string{"2048", "2048", "2048"}, "", nil))
	for _, want := range []string{"frames of delay", "track beat", "6144", "4096", "track bass", "h1 2048 frames", "h2 2048 frames", "h3 2048 frames"} {
		if !strings.Contains(got, want) {
			t.Errorf("track path: %q does not contain %q", got, want)
		}
	}
	// Two inserts on the track plus a bus insert that takes the path past 4096.
	got = validateText(t, convolutionPathScore([]string{"2048", "2048"}, "room", []string{"64"}))
	for _, want := range []string{"frames of delay", "track beat", "4160", "h1 2048 frames in track bass", "h2 2048 frames in track bass", "b1 64 frames in bus room"} {
		if !strings.Contains(got, want) {
			t.Errorf("bus path: %q does not contain %q", got, want)
		}
	}
	// The longest path can be a bus path: the bus's own insert counts too.
	got = validateText(t, convolutionPathScore([]string{"2048"}, "room", []string{"2048", "128"}))
	if !strings.Contains(got, "frames of delay") || !strings.Contains(got, "b2 128 frames in bus room") {
		t.Errorf("bus chain: got %q", got)
	}
}

func TestConvolutionInsertPathOfExactlyTheLimitPassesAndRenders(t *testing.T) {
	for _, source := range []string{
		convolutionPathScore([]string{"2048", "2048"}, "", nil),
		convolutionPathScore([]string{"2048"}, "room", []string{"2048"}),
	} {
		if got := validateText(t, source); got != "" {
			t.Fatalf("4096 frames refused: %s\n%s", got, source)
		}
		cfg, err := CompileEngine(masterProject(t, source), 48000, 128)
		if err != nil {
			t.Fatalf("CompileEngine: %v", err)
		}
		e, err := engine.New(cfg)
		if err != nil {
			t.Fatalf("engine.New refused a path the check accepts: %v", err)
		}
		if got := e.TrackLatencyFrames(); got != 4096 {
			t.Fatalf("track latency = %d, want 4096", got)
		}
		var l, r [128]float32
		e.Render(l[:], r[:])
	}
	// One frame past the limit is refused by the check.
	if got := validateText(t, convolutionPathScore([]string{"2048", "2048", "64"}, "", nil)); !strings.Contains(got, "frames of delay") {
		t.Errorf("4160 frames: got %q", got)
	}
}

// A gate's lookahead is a time, so it is twice as many frames at 96000 Hz,
// while a partition is the same frames at every rate. This path is 4064 frames
// longer than the plain track at 44100 and 48000 Hz, and 4544 at 96000 Hz.
func TestConvolutionInsertAlignmentIsCheckedAtEveryRate(t *testing.T) {
	source := `cicada 2
tempo 120
fx h1 convolution { preset = room partition = 2048frames }
fx h2 convolution { preset = room partition = 1024frames }
fx h3 convolution { preset = room partition = 512frames }
fx g gate { lookahead = 10ms }
track bass acid { insert = h1 -> h2 -> h3 -> g }
track beat drums {}
pattern riff { 1 . . . }
pattern beat-a drums { bd: x... }
scene main { bass = riff beat = beat-a }
song { main }
`
	got := validateText(t, source)
	if !strings.Contains(got, "at 96000 Hz track beat needs 4544 frames of delay") || !strings.Contains(got, "g 960 frames in track bass") {
		t.Fatalf("got %q, want a refusal at 96000 Hz only", got)
	}
	// The check visits 44100 and 48000 Hz before 96000 Hz, so a refusal that
	// names 96000 Hz means the lower rates passed.
	if got := validateText(t, strings.Replace(source, "lookahead = 10ms", "lookahead = 1ms", 1)); got != "" {
		t.Errorf("a short lookahead was refused: %s", got)
	}
}

// sendPathScore puts a track on a bus with convolution inserts of the given
// partitions, and sends the track to a second bus. The send is delayed by the
// latency of the first bus.
func sendPathScore(partitions []string) string {
	var b strings.Builder
	b.WriteString("cicada 2\ntempo 120\n")
	var ids []string
	for i, part := range partitions {
		fmt.Fprintf(&b, "fx c%d convolution { preset = room mix = 0.3 partition = %sframes }\n", i+1, part)
		ids = append(ids, fmt.Sprintf("c%d", i+1))
	}
	fmt.Fprintf(&b, "fx eqx eq { frequency = 8kHz gain = 0dB }\nbus drums { insert = %s }\nbus par { insert = eqx }\n", strings.Join(ids, " -> "))
	b.WriteString("track beat drums { out = drums send par = -6dB }\npattern beat-a drums { bd: ....X........... }\nscene main { beat = beat-a }\nsong { main }\n")
	return b.String()
}

func TestConvolutionInsertSendDelayOverTheLimitIsRefused(t *testing.T) {
	got := validateText(t, sendPathScore([]string{"2048", "2048", "2048"}))
	for _, want := range []string{"at 44100 Hz", "send from track beat to bus par", "6144 frames", "bus drums", "c1 2048 frames in bus drums", "c3 2048 frames in bus drums"} {
		if !strings.Contains(got, want) {
			t.Errorf("got %q, want it to contain %q", got, want)
		}
	}
	// A send to a bus that holds no convolution is checked too.
	plain := strings.Replace(sendPathScore([]string{"2048", "2048", "2048"}), "send par = -6dB", "", 1)
	if got := validateText(t, plain); got != "" {
		t.Errorf("without the send the score is valid: %s", got)
	}
}

func TestConvolutionInsertSendDelayOfExactlyTheLimitRenders(t *testing.T) {
	source := sendPathScore([]string{"2048", "2048"})
	if got := validateText(t, source); got != "" {
		t.Fatalf("4096 frames refused: %s", got)
	}
	cfg, err := CompileEngine(masterProject(t, source), 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatalf("engine.New refused a send the check accepts: %v", err)
	}
	var l, r [128]float32
	e.Render(l[:], r[:])
}
