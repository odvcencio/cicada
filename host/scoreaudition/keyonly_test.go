package scoreaudition

import (
	"fmt"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// routeScore is two drum tracks: trig, with the routing under test, and kick,
// which plays to the music bus. buses holds the bus declarations.
func routeScore(buses, trigRoute string, bars int) string {
	return fmt.Sprintf(`cicada 2
tempo 120
key a minor
fx verb reverb { mix = 1 }
%s
track trig drums { %s }
track kick drums {}
pattern p drums { bd: X... X... X... X... }
scene s { trig = p kick = p }
song { s*%d }
`, buses, trigRoute, bars)
}

// keyOnlyOf compiles a score and returns the track ids that keyOnlyTracks marks.
func keyOnlyOf(t *testing.T, source string) []string {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse: %s", d.Error())
		}
	}
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatalf("no project: %v", ds)
	}
	var ids []string
	for ti, k := range keyOnlyTracks(p) {
		if k {
			ids = append(ids, p.Tracks[ti].ID)
		}
	}
	return ids
}

// TestKeyOnlyRule walks each branch of the rule in keyOnlyTracks: a track is
// key only when every output path (its out, its sends to buses, its sends to
// returns, and the buses those feed) ends at a muted bus.
func TestKeyOnlyRule(t *testing.T) {
	cases := []struct {
		name, buses, route string
		want               bool
	}{
		{"out is a muted bus", `bus ghost { mute = on }`, `out = ghost`, true},
		{"out is a bus that is not muted", `bus ghost {}`, `out = ghost`, false},
		{"out is the default music bus", `bus ghost { mute = on }`, ``, false},
		{"muted out and a send to a reverb return", `bus ghost { mute = on }`, `out = ghost send verb = -12dB`, false},
		{"muted out and a reverb send at zero gain", `bus ghost { mute = on }`, `out = ghost send verb = 0`, true},
		{"muted out and a send to a bus that is heard", `bus ghost { mute = on } bus live {}`, `out = ghost send live = -6dB`, false},
		{"muted out and a send to another muted bus", `bus ghost { mute = on } bus ghost2 { mute = on }`, `out = ghost send ghost2 = -6dB`, true},
		{"out is a bus that feeds a muted bus", `bus a { out = b } bus b { mute = on }`, `out = a`, true},
		{"out is a bus that feeds a bus that is heard", `bus a { out = b } bus b {}`, `out = a`, false},
		{"out feeds a muted bus, and the first bus sends to a return", `bus a { out = b send verb = -9dB } bus b { mute = on }`, `out = a`, false},
		{"out feeds a muted bus, and the first bus sends to a heard bus", `bus a { out = b send c = -9dB } bus b { mute = on } bus c {}`, `out = a`, false},
		{"muted bus with an out of master", `bus ghost { mute = on out = master }`, `out = ghost`, true},
		{"level off with nothing that can raise it is silent", `bus ghost { level = off }`, `out = ghost`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := keyOnlyOf(t, routeScore(c.buses, c.route, 1))
			if has := len(got) == 1 && got[0] == "trig"; has != c.want {
				t.Errorf("key only tracks %v, want trig %v", got, c.want)
			}
			if strings.Contains(strings.Join(got, ","), "kick") {
				t.Errorf("kick plays to music and is never key only: %v", got)
			}
		})
	}
}

// TestAuditionSkipsKeyOnlyTrack: a track routed only to a muted bus is marked
// key_only, and takes no part in a verdict about the mix. The control score
// routes the same track to a bus that is not muted: every measure then counts it.
func TestAuditionSkipsKeyOnlyTrack(t *testing.T) {
	const bars = minRepeatRun
	ghost := analyze(t, routeScore(`bus ghost { mute = on }`, `out = ghost`, bars))
	live := analyze(t, routeScore(`bus ghost {}`, `out = ghost`, bars))

	tr := track(t, ghost, "trig")
	if !tr.KeyOnly {
		t.Fatal("trig is routed only to a muted bus and must be key_only")
	}
	if tr.Masked || tr.Silent {
		t.Errorf("a key only has no masked or silent verdict: masked %v silent %v", tr.Masked, tr.Silent)
	}
	if tr.EnergySharePct != 0 {
		t.Errorf("energy_share_pct %v, want 0", tr.EnergySharePct)
	}
	if kick := track(t, ghost, "kick"); kick.KeyOnly || kick.EnergySharePct < 99.9 {
		t.Errorf("kick is the whole mix: key_only %v share %v", kick.KeyOnly, kick.EnergySharePct)
	}
	for _, code := range []string{"repeat_long_run"} {
		for _, a := range ghost.Report.Advice {
			if a.Code == code && a.Where != nil && a.Where.Track == "trig" {
				t.Errorf("advice %s names the key only: %s", code, a.Message)
			}
		}
	}
	mentions := func(a *Analysis) (owners, sections, peaks int) {
		for _, b := range a.Report.Bars {
			for _, o := range b.Bands {
				if o.Owner == "trig" || o.Second == "trig" {
					owners++
				}
			}
			for _, id := range derefStrings(b.Sounding) {
				if id == "trig" {
					owners++
				}
			}
		}
		for _, s := range a.Report.Sections {
			for _, id := range s.Tracks {
				if id == "trig" {
					sections++
				}
			}
		}
		for _, p := range a.Report.Peaks {
			for _, part := range p.PreMasterParts {
				if part.ID == "trig" {
					peaks++
				}
			}
		}
		return
	}
	if o, s, p := mentions(ghost); o+s+p != 0 {
		t.Errorf("a key only is named %d times in band owners and sounding lists, %d in sections, %d in peak parts; want none", o, s, p)
	}

	// The control: the same track on a bus that is not muted is in the mix.
	lt := track(t, live, "trig")
	if lt.KeyOnly {
		t.Fatal("trig on a bus that is not muted must not be key_only")
	}
	if lt.EnergySharePct == 0 {
		t.Error("control: trig on a live bus has a share of the mix")
	}
	if o, s, p := mentions(live); o == 0 || s == 0 || p == 0 {
		t.Errorf("control: the same track in the mix is named in band owners (%d), sections (%d) and peak parts (%d)", o, s, p)
	}
	repeats := false
	for _, a := range live.Report.Advice {
		repeats = repeats || a.Code == "repeat_long_run" && a.Where != nil && a.Where.Track == "trig"
	}
	if !repeats {
		t.Error("control: a track that repeats one bar 16 times gets repeat_long_run, so the skip above can fail")
	}

	// A route with one muted path and one heard path is in the mix.
	mixed := analyze(t, routeScore("bus ghost { mute = on }", `out = ghost send verb = -12dB`, 2))
	if track(t, mixed, "trig").KeyOnly {
		t.Error("a track with one muted path and a send to a heard reverb is not key_only")
	}
	if len(mixed.Report.Tracks) != 2 {
		t.Errorf("tracks %d, want 2", len(mixed.Report.Tracks))
	}
	text := textOf(ghost)
	if !strings.Contains(text, "key only") {
		t.Errorf("the text report must say key only:\n%s", text)
	}
	if strings.Contains(textOf(live), "key only") {
		t.Error("the text report says key only for a track in the mix")
	}
}

func derefStrings(p *[]string) []string {
	if p == nil {
		return nil
	}
	return *p
}

// TestKeyOnlyAddsNoHarmony: a pitched track on a muted bus is not heard, so
// the harmony that the audition reads from the pitched stems must not use it.
func TestKeyOnlyAddsNoHarmony(t *testing.T) {
	score := func(route string) string {
		return fmt.Sprintf(`cicada 2
tempo 120
key a minor
bus ghost { mute = on }
track lead acid { %s }
track kick drums {}
pattern line { 1 - - - 3 - - - 5 - - - 3 - - - }
pattern p drums { bd: X... X... X... X... }
scene s { lead = line kick = p }
song { s*2 }
`, route)
	}
	heard := analyze(t, score(``))
	if m := heard.Report.Bars[0].Match; m == "silent" {
		t.Fatalf("control: a lead on the music bus is heard, match %q", m)
	}
	ghost := analyze(t, score(`out = ghost`))
	if !track(t, ghost, "lead").KeyOnly {
		t.Fatal("lead on a muted bus must be key_only")
	}
	if m := ghost.Report.Bars[0].Match; m != "silent" {
		t.Errorf("a key only adds no harmony: bar 1 match %q, want silent", m)
	}
}

// TestKeyOnlyLegacySendGains: a project built in code may set only the
// legacy send gains (SendA for the delay return, SendB for the reverb return),
// with no entry in Sends. Either one is a heard path.
func TestKeyOnlyLegacySendGains(t *testing.T) {
	score, _ := notation.Parse([]byte(routeScore(`bus ghost { mute = on }`, `out = ghost`, 1)))
	p, _ := project.FromScore(score)
	if p == nil {
		t.Fatal("no project")
	}
	trig := -1
	for ti, tr := range p.Tracks {
		if tr.ID == "trig" {
			trig = ti
		}
	}
	if !keyOnlyTracks(p)[trig] {
		t.Fatal("control: trig is key only before a send gain is set")
	}
	for _, set := range []func(*project.Mixer){func(m *project.Mixer) { m.SendA = 0.3 }, func(m *project.Mixer) { m.SendB = 0.3 }} {
		q, _ := project.FromScore(score)
		set(&q.Tracks[trig].Mixer)
		if keyOnlyTracks(q)[trig] {
			t.Error("a track with a legacy send gain is heard through the return")
		}
	}
}

// raiseScore is the two-track score of routeScore with a send to a reverb
// that is written at zero, a bus ghost, and one more declaration (extra) and
// scene setting (setting) that may move a level.
func raiseScore(bus, extra, setting string) string {
	return fmt.Sprintf(`cicada 2
tempo 120
key a minor
fx verb reverb { mix = 1 }
bus ghost { %s }
track trig drums { out = ghost send verb = 0 }
track kick drums {}
pattern p drums { bd: X... X... X... X... }
lfo l { wave = sine rate = 1bars }
%s
scene s { trig = p kick = p %s }
song { s*2 }
`, bus, extra, setting)
}

// TestKeyOnlyLevelsThatMove: a send written at 0 and a bus at level = off are
// heard when a lane, a scene setting, a macro, a modulation route or a MIDI
// mapping can move that very level, and silent otherwise. Each mechanism that
// the language allows for a send level and for a bus level has a case.
func TestKeyOnlyLevelsThatMove(t *testing.T) {
	sendCases := []struct{ name, extra, setting string }{
		{"a lane", `automate trig.send.verb { @1.1.1 off @2.1.1 -6dB step }`, ``},
		{"a scene setting", ``, `trig.send.verb = -6dB`},
		{"a macro", `live { macro w -> trig.send.verb 0..0.5 }`, ``},
		{"a modulation route", `mod l -> trig.send.verb depth = 0.3`, ``},
		{"a MIDI mapping", "midi {\n port k\n k cc 1 -> trig.send.verb 0..0.5\n}", ``},
	}
	for _, c := range sendCases {
		t.Run("zero send raised by "+c.name, func(t *testing.T) {
			if got := keyOnlyOf(t, raiseScore("mute = on", c.extra, c.setting)); len(got) != 0 {
				t.Errorf("key only %v: the send can be raised, so trig is heard through the reverb", got)
			}
		})
	}
	busCases := []struct{ name, extra, setting string }{
		{"a lane", `automate ghost.level { @1.1.1 -40dB @2.1.1 -6dB step }`, ``},
		{"a scene setting", ``, `ghost.level = -6dB`},
		{"a macro", `live { macro w -> ghost.level -40dB..0dB }`, ``},
		{"a MIDI mapping", "midi {\n port k\n k cc 1 -> ghost.level -40dB..0dB\n}", ``},
	}
	for _, c := range busCases {
		t.Run("level off raised by "+c.name, func(t *testing.T) {
			if got := keyOnlyOf(t, raiseScore("level = off", c.extra, c.setting)); len(got) != 0 {
				t.Errorf("key only %v: the bus can be lifted, so trig can be heard", got)
			}
		})
	}
	t.Run("a zero send nothing raises", func(t *testing.T) {
		if got := keyOnlyOf(t, raiseScore("mute = on", "", "")); len(got) != 1 {
			t.Errorf("key only %v, want trig", got)
		}
	})
	t.Run("a lane on another level does not count", func(t *testing.T) {
		// kick has no send; trig.pan and ghost.pan are not the send or the level.
		if got := keyOnlyOf(t, raiseScore("level = off", `automate trig.pan { @1.1.1 -0.5 @2.1.1 0.5 step }`, ``)); len(got) != 1 {
			t.Errorf("key only %v, want trig", got)
		}
	})
	t.Run("a lane on a muted bus level is refused, so mute stays silent", func(t *testing.T) {
		score, _ := notation.Parse([]byte(raiseScore("mute = on", `automate ghost.level { @1.1.1 -40dB @2.1.1 -6dB step }`, ``)))
		p, ds := project.FromScore(score)
		refused := p == nil
		for _, d := range ds {
			refused = refused || d.Severity == "error"
		}
		if refused {
			return
		}
		if got := keyOnlyTracks(p); !got[0] {
			t.Errorf("a lane on a muted bus is accepted and trig is not key only: %v", got)
		}
	})
}

// TestAuditionCountsATrackHeardThroughARaisedSend: a track whose reverb send
// is written at 0 and raised by a lane in bar 2 is heard in bar 2, so audition
// does not mark it key_only and the track takes part in the mix.
func TestAuditionCountsATrackHeardThroughARaisedSend(t *testing.T) {
	source := raiseScore("mute = on", `automate trig.send.verb { @1.1.1 off @2.1.1 -6dB step }`, "")
	a := analyze(t, source)
	if track(t, a, "trig").KeyOnly {
		t.Error("trig is heard through the reverb in bar 2 and must not be key_only")
	}
	silent := analyze(t, raiseScore("level = off", "", ""))
	if !track(t, silent, "trig").KeyOnly {
		t.Error("a bus at level = off that nothing raises is silent: trig must be key_only")
	}
}

// TestKeyOnlyThatIsMutedKeysNothing: the key is read after the track's mute,
// so a muted key track has a silent stem. The report keeps both flags and the
// text row says the track keys nothing.
func TestKeyOnlyThatIsMutedKeysNothing(t *testing.T) {
	a := analyze(t, routeScore(`bus ghost { mute = on }`, `out = ghost mute = on`, 1))
	tr := track(t, a, "trig")
	if !tr.KeyOnly || !tr.Silent {
		t.Fatalf("a muted key track: key_only %v silent %v, want both", tr.KeyOnly, tr.Silent)
	}
	if text := textOf(a); !strings.Contains(text, "key only, and silent") || !strings.Contains(text, "keys nothing") {
		t.Errorf("the text row does not say the track keys nothing:\n%s", text)
	}
}
