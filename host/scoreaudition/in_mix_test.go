package scoreaudition

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// busScore has a guitar and a piano on a group bus whose level is busDB, and a
// bass straight to the music bus.
func busScore(busDB int) string {
	s := strings.Replace(skankMajor, "track guitar pluck {}", fmt.Sprintf("bus gbus { out = master level = %ddB }\ntrack guitar pluck { out = gbus }", busDB), 1)
	return s
}

func TestInMixLevelFollowsBusGain(t *testing.T) {
	hot := analyze(t, busScore(0))
	quiet := analyze(t, busScore(-20))
	for _, id := range []string{"guitar", "piano", "bass", "kit"} {
		h, q := track(t, hot, id), track(t, quiet, id)
		if h.RMSdBFS != q.RMSdBFS {
			t.Errorf("%s rms_dbfs %.1f vs %.1f: the track's own level must not move with a bus", id, h.RMSdBFS, q.RMSdBFS)
		}
		t.Logf("%s rms %.1f in_mix hot %.1f quiet %.1f bus_gain %v/%v band_vs_mix %.1f/%.1f", id, h.RMSdBFS, h.InMixRMSdBFS, q.InMixRMSdBFS, h.BusGainDB, q.BusGainDB, h.BandVsMixDB, q.BandVsMixDB)
	}
	g0, g20 := track(t, hot, "guitar"), track(t, quiet, "guitar")
	if g0.BusGainDB == nil || g20.BusGainDB == nil {
		t.Fatal("guitar is on a bus and must report bus_gain_db")
	}
	if d := g0.InMixRMSdBFS - g20.InMixRMSdBFS; math.Abs(d-20) > 0.1 {
		t.Errorf("in_mix_rms_dbfs differs by %.2f dB between bus levels 0 and -20, want 20 +- 0.1", d)
	}
	// A bus at 0 dB with centred pan still loses 3 dB to the constant-power
	// pan law (kernel/mix.NewTrack), as the engine mixes it.
	if math.Abs(*g0.BusGainDB+3) > 0.1 {
		t.Errorf("a 0 dB bus reports bus_gain_db %.2f, want -3 (pan law)", *g0.BusGainDB)
	}
	if track(t, quiet, "bass").BusGainDB != nil {
		t.Error("bass has no bus and must omit bus_gain_db")
	}
	if g20.BandVsMixDB >= g0.BandVsMixDB-10 {
		t.Errorf("band_vs_mix_db %.1f at -20 dB bus vs %.1f at 0 dB: the bus must lower it", g20.BandVsMixDB, g0.BandVsMixDB)
	}
	if hot.Report.TrackMeasures != "in_mix" {
		t.Errorf("track_measures %q", hot.Report.TrackMeasures)
	}
}

func TestInMixNestedBusGainIsProduct(t *testing.T) {
	src := strings.Replace(skankMajor, "track guitar pluck {}", "bus outer { out = master level = -6dB }\nbus inner { out = outer level = -10dB }\ntrack guitar pluck { out = inner }", 1)
	g := track(t, analyze(t, src), "guitar")
	// -10 dB and -6 dB, plus a 3 dB pan-law loss in each of the two buses.
	if g.BusGainDB == nil || math.Abs(*g.BusGainDB+22) > 0.3 {
		t.Errorf("guitar through -10 dB then -6 dB buses: bus_gain_db %v, want -22 +- 0.3", g.BusGainDB)
	}
}

// partialScore plays the guitar in the first four of twelve bars.
func partialScore() string {
	s := strings.Replace(skankMajor, "scene groove {", "pattern rest16 notes {\n  . . . . . . . . . . . . . . . .\n}\nscene full {\n  guitar = rest16\n  piano = guitar-skank\n  bass = bass-line\n  kit = beat\n}\nscene groove {", 1)
	return strings.Replace(s, "song { groove*4 }", "song { groove*4 full*8 }", 1)
}

func TestMaskingUsesTheBarsWhereTheTrackSounds(t *testing.T) {
	src := partialScore()
	// groove*4 is 4 bars, so the guitar sounds in bars 1-4 of 12.
	whole := analyze(t, src)
	g := track(t, whole, "guitar")
	if g.ActiveBars < 1 || g.ActiveBars > 4 {
		t.Fatalf("guitar active in %d bars, want 1 to 4 of 12", g.ActiveBars)
	}
	head := analyzeWith(t, src, Options{From: 0, Bars: 4})
	h := track(t, head, "guitar")
	if math.Abs(g.BandVsMixDB-h.BandVsMixDB) > 0.1 {
		t.Errorf("band_vs_mix_db over the song %.1f, over bars 1-4 alone %.1f; want within 0.1", g.BandVsMixDB, h.BandVsMixDB)
	}
}

func TestMaskingResting(t *testing.T) {
	// A track that never plays has no verdict.
	src := strings.Replace(skankMajor, "  kit = beat\n}", "  kit = beat\n}\nscene quiet {\n  kit = beat\n}", 1)
	src = strings.Replace(src, "song { groove*4 }", "song { quiet*2 }", 1)
	a := analyze(t, src)
	g := track(t, a, "guitar")
	if g.Masked || g.BandVsMixDB != 0 || len(g.MaskingBands) != 0 {
		t.Errorf("resting guitar: masked=%v band_vs_mix_db=%.1f bands=%v, want false, 0, none", g.Masked, g.BandVsMixDB, g.MaskingBands)
	}
}

func TestNoBusKeepsOwnLevel(t *testing.T) {
	a := analyze(t, skankMajor)
	for _, tr := range a.Report.Tracks {
		if tr.BusGainDB != nil || tr.InMixRMSdBFS != tr.RMSdBFS {
			t.Errorf("%s without a bus: in_mix %.1f rms %.1f bus_gain %v", tr.ID, tr.InMixRMSdBFS, tr.RMSdBFS, tr.BusGainDB)
		}
	}
}

// stabScore plays one guitar chord per bar, on step 1 or on step 9.
func stabScore(step int) string {
	row := func(chord string) string {
		cells := make([]string, 16)
		for i := range cells {
			cells[i] = "."
		}
		cells[step-1] = chord
		return strings.Join(cells, " ")
	}
	i := strings.Index(skankMajor, "pattern guitar-skank notes {")
	j := strings.Index(skankMajor[i:], "}\n") + i
	pat := "pattern guitar-skank notes {\n  " + row("[c4 e4 g4]") + "\n  " + row("[c4 f4 a4]") + "\n  " + row("[d4 g4 b4]") + "\n  " + row("[c4 e4 g4]") + "\n"
	return skankMajor[:i] + pat + skankMajor[j:]
}

// A chord on beat 1 of each bar must get a masking verdict, as the same chord
// on step 9 does: the bars measured are those of sounding_spans.
func TestMaskingCountsATrackThatPlaysAtBarStart(t *testing.T) {
	first := track(t, analyze(t, stabScore(1)), "guitar")
	ninth := track(t, analyze(t, stabScore(9)), "guitar")
	if len(first.SoundingSpans) == 0 || len(first.MaskingBands) == 0 {
		t.Fatalf("beat-1 chord: sounding_spans %v masking_bands %v, want both set", first.SoundingSpans, first.MaskingBands)
	}
	if first.BandVsMixDB == 0 {
		t.Errorf("beat-1 chord has band_vs_mix_db 0: the bars were not measured")
	}
	if math.Abs(first.BandVsMixDB-ninth.BandVsMixDB) > 6 {
		t.Errorf("band_vs_mix_db %.1f on step 1 vs %.1f on step 9, want within 6 dB", first.BandVsMixDB, ninth.BandVsMixDB)
	}
	t.Logf("step 1 %.1f %v, step 9 %.1f %v", first.BandVsMixDB, first.MaskingBands, ninth.BandVsMixDB, ninth.MaskingBands)
}

// A send into a bus adds to the bus's output, not only to its inputs, so the
// gain of the tracks on the bus must not count it as gain.
func TestInMixBusGainIgnoresSendsIntoTheBus(t *testing.T) {
	const score = `cicada 2
tempo 120
key a minor
seed 4242
bus grp { level = 0dB }
track beat drums { SEND }
track bass acid { cutoff = 620Hz out = grp }
pattern riff { 1 1 1 1 | 5 5 5 5 | 1 1 1 1 | 3 3 3 3 }
pattern beat-a drums {
  bd: X...x...X...x...
  sd: ....X.......X...
}
scene main { bass = riff beat = beat-a }
song { main*2 }
`
	without := track(t, analyze(t, strings.Replace(score, "SEND", "", 1)), "bass")
	if without.BusGainDB == nil {
		t.Fatal("bass is on a bus and must report bus_gain_db")
	}
	for name, send := range map[string]string{"post": "send grp = 0dB", "pre": "send grp = 0dB pre"} {
		got := track(t, analyze(t, strings.Replace(score, "SEND", send, 1)), "bass")
		if got.BusGainDB == nil {
			t.Fatalf("%s: bass must report bus_gain_db", name)
		}
		if d := *got.BusGainDB - *without.BusGainDB; math.Abs(d) > 0.1 {
			t.Errorf("%s send: bus_gain_db %.2f with the send, %.2f without; want within 0.1 dB", name, *got.BusGainDB, *without.BusGainDB)
		}
	}
}

// The kit sits on the music bus, so its stem file is the tap times the music
// gain (-3 dB), while a send takes the tap. The bus gain with a post send from
// the kit must still be the bus's own level and pan law, -6 dB - 3 dB, within
// 0.1 dB.
func TestInMixBusGainWithAPostSendFromAMusicBusTrack(t *testing.T) {
	base := strings.Replace(skankMajor, "track guitar pluck {}", "bus gbus { out = master level = -6dB }\ntrack guitar pluck { out = gbus }", 1)
	src := strings.Replace(base, "track kit drums {", "track kit drums { send gbus = 0dB", 1)
	if src == base {
		t.Fatal("the fixture's kit track header changed")
	}
	g := track(t, analyze(t, src), "guitar")
	if g.BusGainDB == nil || math.Abs(*g.BusGainDB+9) > 0.1 {
		t.Fatalf("guitar bus_gain_db %v with a post send from the kit, want -9 +- 0.1", g.BusGainDB)
	}
}
