package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

const busSendMusic = `cicada 2
tempo 120
fx hall reverb { decay = 1.2s }
fx plate reverb { decay = 0.8s }
fx air eq { frequency = 8kHz gain = 3dB }
bus room { insert = hall -> air level = -6dB }
bus drums { send room = -15dB pre out = master }
bus quiet { mute = on }
bus gone { level = off }
track vox acid { send room = -12dB send plate = 0.25 }
track snare acid { send room = 0.5 pre out = drums }
pattern p acid steps=4 { c3 . . . }
scene main { vox=p snare=p }
song { main }
`

func TestSendsToBusesCompileToTheEngine(t *testing.T) {
	p := masterProject(t, busSendMusic)
	if err := ValidateProject(p); err != nil {
		t.Fatalf("ValidateProject: %v", err)
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if cfg.Routing == nil {
		t.Fatal("no routing compiled")
	}
	if got := cfg.Routing.TrackBusSends; len(got) != 2 || len(got[0]) != 1 || got[0][0].Bus != 1 || got[0][0].Pre ||
		got[0][0].Gain < .2 || got[0][0].Gain > .26 || len(got[1]) != 1 || got[1][0] != (engine.BusSendConfig{Bus: 1, Gain: .5, Pre: true}) {
		t.Fatalf("TrackBusSends = %+v", got)
	}
	// drums is bus 2; its send goes to room, bus 1, before the fader.
	if got := cfg.Routing.BusBusSends; len(got) != 2 || len(got[1]) != 1 || got[1][0].Bus != 1 || !got[1][0].Pre || got[0] != nil {
		t.Fatalf("BusBusSends = %+v", got)
	}
	// The send to the plate reverb still goes to its return, not to a bus.
	if cfg.ReverbB == nil {
		t.Fatal("the send to the plate reverb lost its return")
	}
	room, quiet, gone := cfg.GroupBuses[0], cfg.GroupBuses[2], cfg.GroupBuses[3]
	if room.Mute || room.Off {
		t.Fatalf("room is muted: %+v", room)
	}
	if !quiet.Mute || quiet.Off {
		t.Fatalf("mute = on must set Mute and not Off: %+v", quiet)
	}
	if gone.Mute || !gone.Off {
		t.Fatalf("level = off must keep setting Off and not Mute: %+v", gone)
	}
}

func TestScoreWithoutBusSendsCompilesNoBusRouting(t *testing.T) {
	p := masterProject(t, strings.Replace(strings.Replace(busSendMusic, "send room = -12dB ", "", 1), "send room = 0.5 pre ", "", 1))
	p.Buses[1].Mixer.Sends = nil
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Routing != nil && (cfg.Routing.TrackBusSends != nil || cfg.Routing.BusBusSends != nil) {
		t.Fatalf("routing = %+v", cfg.Routing)
	}
}

func TestBusSendsRoundTripThroughSource(t *testing.T) {
	p := masterProject(t, busSendMusic)
	source, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	if !SemanticEqual(p, masterProject(t, string(source))) {
		t.Fatalf("source lost a send or the mute:\n%s", source)
	}
}

func TestBusSendRoutingMustBeAcyclic(t *testing.T) {
	score, _ := notation.Parse([]byte(strings.Replace(busSendMusic, "bus room { insert", "bus room { send drums = -6dB insert", 1)))
	if score == nil {
		t.Fatal("parse failed")
	}
	ds := notation.Validate(score)
	cycle := false
	for _, d := range ds {
		cycle = cycle || d.Code == "CICADA-ROUTE"
	}
	if !cycle {
		t.Fatalf("room sends to drums and drums sends to room: want CICADA-ROUTE, got %+v", ds)
	}
	p := masterProject(t, busSendMusic)
	p.Buses[0].Mixer.Sends = append(p.Buses[0].Mixer.Sends, MixerSend{To: "drums", Level: Value{Unit: "db", Number: ptr(-6.0)}, Tap: "post"})
	if _, err := ValidateGroupBusDAG(p.Buses); err == nil || !strings.Contains(err.Error(), "CICADA-ROUTE") || !strings.Contains(err.Error(), "send routing forms a cycle") {
		t.Fatalf("ValidateGroupBusDAG = %v, want a send cycle", err)
	}
}

func TestValidateGroupBusDAGOrdersSendTargetsLast(t *testing.T) {
	p := masterProject(t, busSendMusic)
	order, err := ValidateGroupBusDAG(p.Buses)
	if err != nil {
		t.Fatal(err)
	}
	// room (0) is fed by drums (1) through a send, so drums comes first; quiet
	// (2) and gone (3) keep their declaration order.
	want := []int{1, 0, 2, 3}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestProjectRefusesBadBusSends(t *testing.T) {
	for name, edit := range map[string]func(*Project){
		"to own out": func(p *Project) { p.Tracks[1].Mixer.Sends[0].To = "drums" },
		"twice": func(p *Project) {
			p.Tracks[0].Mixer.Sends = append(p.Tracks[0].Mixer.Sends, p.Tracks[0].Mixer.Sends[0])
		},
		"bus to its out": func(p *Project) { p.Buses[1].Mixer.Out = stringPointer("room") },
		"bus to itself":  func(p *Project) { p.Buses[1].Mixer.Sends[0].To = "drums" },
		"level":          func(p *Project) { p.Tracks[0].Mixer.Sends[0].Level = Value{Unit: "ratio", Number: ptr(1.5)} },
	} {
		p := masterProject(t, busSendMusic)
		edit(p)
		if err := ValidateProject(p); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	p := masterProject(t, busSendMusic)
	p.Buses[2].Mixer.Solo = true
	if err := ValidateProject(p); err == nil || !strings.Contains(err.Error(), "solo is not implemented") {
		t.Errorf("bus solo: got %v", err)
	}
}

func TestAutomationCannotReachASendToABus(t *testing.T) {
	p := masterProject(t, busSendMusic)
	for _, path := range []string{"vox.send.room", "drums.send.room"} {
		_, err := ResolveParameterPath(p, path)
		if err == nil || !strings.Contains(err.Error(), "send to bus room is fixed until the score is recompiled") {
			t.Errorf("%s: got %v", path, err)
		}
	}
}
