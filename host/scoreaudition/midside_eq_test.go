package scoreaudition

import (
	"fmt"
	"math"
	"testing"
)

// midSideMix is a wide low pad (the chord A1, E2, A2 and C3, then A1, E2, A2
// and E3, each held for a bar, panned 0.6) under a lead panned 0.7. With
// nothing on the master the pad's low side is -7.0 dB under its low mid.
func midSideMix(effects, master string) string {
	return midSideMixAt(effects, master, "poly_keys", "pan = 0.6", "")
}

// midSideMixAt is midSideMix with the pad's voice, its extra settings (a pan,
// an insert, an out) and a block of extra declarations (a group bus) chosen.
func midSideMixAt(effects, master, voice, padSettings, extra string) string {
	return fmt.Sprintf(`cicada 2
title "mid side mix"
tempo 100
key a minor
seed 4242
%s
track pad %s { octave = 2 %s }
track lead acid { octave = 4 level = -3dB pan = 0.7 }
%s
pattern low { [a1 e2 a2 c3] - - - - - - - | [a1 e2 a2 e3] - - - - - - - }
pattern top { e5 . g5 . a5 . g5 . }
scene main { pad = low lead = top }
song { main*4 }
%s
`, effects, voice, padSettings, extra, master)
}

func sideHighpassFX(hz int) string {
	return fmt.Sprintf("fx sides eq { channel = side type = highpass frequency = %dHz q = 0.5412 band2_type = highpass band2_frequency = %dHz band2_q = 1.3066 }", hz, hz)
}

func hasAdvice(a *Analysis, code string) bool {
	for _, advice := range a.Report.Advice {
		if advice.Code == code {
			return true
		}
	}
	return false
}

// A side high-pass of two EQ bands (24 dB per octave) takes a wide low part
// from over the -20 dB threshold of low_end_not_mono to well under it. The
// measured values, with the same pad through the 12 dB per octave width
// effect for comparison, are in the manual.
func TestStereoMixMidSideEQSideHighpassClearsLowEnd(t *testing.T) {
	type row struct {
		name, effects, master string
		fires                 bool
		want                  float64
	}
	for _, tc := range []row{
		{"no effect", "", "", true, -7.0},
		{"side high-pass 100 Hz", sideHighpassFX(100), "master { insert = sides }", true, -16.2},
		{"side high-pass 150 Hz", sideHighpassFX(150), "master { insert = sides }", false, -25.9},
		{"side high-pass 200 Hz", sideHighpassFX(200), "master { insert = sides }", false, -34.1},
		{"width bass_mono 100 Hz, 12 dB per octave", "fx w width { bass_mono = 100Hz }", "master { insert = w }", true, -13.9},
		{"width bass_mono 150 Hz, 12 dB per octave", "fx w width { bass_mono = 150Hz }", "master { insert = w }", true, -19.3},
		{"width bass_mono 200 Hz, 12 dB per octave", "fx w width { bass_mono = 200Hz }", "master { insert = w }", false, -23.8},
		{"mid cut at 250 Hz only", "fx mud eq { channel = mid type = peak frequency = 250Hz q = 1 gain = -2dB }", "master { insert = mud }", true, -6.8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := analyze(t, midSideMix(tc.effects, tc.master))
			mix := a.Report.StereoMix
			if mix == nil || mix.LowSideVsMidDB == nil {
				t.Fatalf("no low_side_vs_mid_db: %+v", mix)
			}
			got := *mix.LowSideVsMidDB
			t.Logf("%s: low_side_vs_mid_db = %.1f", tc.name, got)
			if math.Abs(got-tc.want) > 0.3 {
				t.Errorf("low_side_vs_mid_db = %.1f, want %.1f within 0.3", got, tc.want)
			}
			if fires := hasAdvice(a, "low_end_not_mono"); fires != tc.fires {
				t.Errorf("low_end_not_mono fired = %v, want %v", fires, tc.fires)
			}
			if tc.fires != (got > -20) {
				t.Errorf("advice and threshold disagree at %.1f dB", got)
			}
		})
	}
}

// A shelf on the side moves side_vs_mid_lu, and the same shelf on the mid moves
// it the other way; width_wide fires or clears with it. The values are the
// manual's.
func TestStereoMixMidSideEQShelfMovesSideVsMid(t *testing.T) {
	shelf := func(channel string, gain int) string {
		return fmt.Sprintf("fx sh eq { channel = %s type = high_shelf frequency = 2kHz gain = %ddB }", channel, gain)
	}
	for _, tc := range []struct {
		name, effects, master string
		want                  float64
		wide                  bool
	}{
		{"none", "", "", -6.3, false},
		{"side high shelf -6 dB", shelf("side", -6), "master { insert = sh }", -6.7, false},
		{"side high shelf +6 dB", shelf("side", 6), "master { insert = sh }", -5.2, true},
		{"mid high shelf -6 dB", shelf("mid", -6), "master { insert = sh }", -5.9, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := analyze(t, midSideMix(tc.effects, tc.master))
			if a.Report.StereoMix == nil || a.Report.StereoMix.SideVsMidLU == nil {
				t.Fatalf("no side_vs_mid_lu: %+v", a.Report.StereoMix)
			}
			got := *a.Report.StereoMix.SideVsMidLU
			if math.Abs(got-tc.want) > 0.15 {
				t.Errorf("side_vs_mid_lu = %.1f, want %.1f within 0.15", got, tc.want)
			}
			if fires := hasAdvice(a, "width_wide"); fires != tc.wide {
				t.Errorf("width_wide fired = %v at %.1f LU, want %v", fires, got, tc.wide)
			}
		})
	}
}

// Where the side EQ sits decides what it filters: a track's insert chain runs
// before the pan, so a side high-pass there leaves the width the pan makes, and
// on a mono voice it has no side to filter. A group bus the pad plays into, or
// the master, takes the pan's side away. The values are the manual's.
func TestStereoMixMidSideEQPlacement(t *testing.T) {
	sides := sideHighpassFX(150)
	for _, tc := range []struct {
		name, voice, pad, extra, master string
		want                            float64
		fires                           bool
	}{
		{"no effect", "poly_keys", "pan = 0.6", "", "", -7.0, true},
		{"track insert", "poly_keys", "pan = 0.6 insert = sides", "", "", -5.9, true},
		{"group bus", "poly_keys", "pan = 0.6 out = grp", "bus grp { insert = sides }", "", -25.9, false},
		{"master", "poly_keys", "pan = 0.6", "", "master { insert = sides }", -25.9, false},
		{"mono voice, no effect", "acid", "pan = 0.6", "", "", -5.9, true},
		{"mono voice, track insert", "acid", "pan = 0.6 insert = sides", "", "", -5.9, true},
		{"stereo voice at the centre, no effect", "poly_keys", "pan = 0", "", "", -15.5, true},
		{"stereo voice at the centre, track insert", "poly_keys", "pan = 0 insert = sides", "", "", -35.2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := analyze(t, midSideMixAt(sides, tc.master, tc.voice, tc.pad, tc.extra))
			mix := a.Report.StereoMix
			if mix == nil || mix.LowSideVsMidDB == nil {
				t.Fatalf("no low_side_vs_mid_db: %+v", mix)
			}
			got := *mix.LowSideVsMidDB
			if math.Abs(got-tc.want) > 0.3 {
				t.Errorf("low_side_vs_mid_db = %.1f, want %.1f within 0.3", got, tc.want)
			}
			if fires := hasAdvice(a, "low_end_not_mono"); fires != tc.fires {
				t.Errorf("low_end_not_mono fired = %v at %.1f dB, want %v", fires, got, tc.fires)
			}
		})
	}
}
