//go:build !tinygo || band

package drum

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
)

func renderPeak(k *Kit, frames int) float64 {
	peak := 0.0
	for i := 0; i < frames; i++ {
		l, r := k.NextStereo()
		if math.IsNaN(float64(l)) || math.IsNaN(float64(r)) || math.IsInf(float64(l), 0) || math.IsInf(float64(r), 0) {
			return math.NaN()
		}
		if a := math.Abs(float64(l)); a > peak {
			peak = a
		}
		if a := math.Abs(float64(r)); a > peak {
			peak = a
		}
	}
	return peak
}

func bindTestKit(t *testing.T, lane Lane, role modeledkit.BandDrumRole, roll bool) *Kit {
	t.Helper()
	kit, err := New(48_000, 777)
	if err != nil {
		t.Fatal(err)
	}
	if err := kit.BindBattery(lane, role, -6, 0, roll); err != nil {
		t.Fatal(err)
	}
	return kit
}

func TestBindBatteryRolesRender(t *testing.T) {
	roles := []modeledkit.BandDrumRole{
		modeledkit.BandDrumSnare,
		modeledkit.BandDrumQuad1, modeledkit.BandDrumQuad2,
		modeledkit.BandDrumQuad3, modeledkit.BandDrumQuad4,
		modeledkit.BandDrumBass1, modeledkit.BandDrumBass2,
		modeledkit.BandDrumBass3, modeledkit.BandDrumBass4,
		modeledkit.BandDrumBass5,
		modeledkit.BandDrumConcertSnare, modeledkit.BandDrumTimpani1,
		modeledkit.BandDrumTimpani2, modeledkit.BandDrumTimpani3,
		modeledkit.BandDrumConcertBass, modeledkit.BandDrumOrchCrash,
	}
	lanes := []Lane{SD, LT, MT, HT, LT, BD, BD, BD, BD, BD, SD, LT, MT, HT, BD, BD}
	for i, role := range roles {
		kit := bindTestKit(t, lanes[i], role, true)
		kit.Hit(lanes[i], 110, false)
		peak := renderPeak(kit, 9600)
		if math.IsNaN(peak) || peak < 1e-4 || kit.Fault() {
			t.Fatalf("role %s lane %s: peak %g fault %v", role.Name(), Names[lanes[i]], peak, kit.Fault())
		}
	}
}

func TestBindBatteryValidation(t *testing.T) {
	kit, err := New(48_000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := kit.BindBattery(LaneCount, modeledkit.BandDrumSnare, -6, 0, false); err == nil {
		t.Fatal("bad lane accepted")
	}
	if err := kit.BindBattery(SD, modeledkit.BandDrumCount, -6, 0, false); err == nil {
		t.Fatal("bad role accepted")
	}
	if err := kit.BindBattery(SD, modeledkit.BandDrumSnare, 12, 0, false); err == nil {
		t.Fatal("bad level accepted")
	}
	if err := kit.BindBattery(SD, modeledkit.BandDrumSnare, -6, 2, false); err == nil {
		t.Fatal("bad pan accepted")
	}
	if err := kit.BindBattery(SD, modeledkit.BandDrumSnare, math.NaN(), 0, false); err == nil {
		t.Fatal("NaN level accepted")
	}
}

// Rapid hits 39 ms apart on a roll-enabled lane must keep the head ringing
// continuously: no 5 ms window may fall silent between hits.
func TestBatteryRapidRollKeepsRinging(t *testing.T) {
	kit := bindTestKit(t, SD, modeledkit.BandDrumSnare, true)
	step := int(0.039 * 48000)
	var samples []float32
	kit.Hit(SD, 100, false)
	for hit := 0; hit < 10; hit++ {
		for i := 0; i < step; i++ {
			l, r := kit.NextStereo()
			samples = append(samples, l, r)
		}
		kit.Hit(SD, 100, false)
	}
	for i := 0; i < 4800; i++ {
		l, r := kit.NextStereo()
		samples = append(samples, l, r)
	}
	window := 480 // 10 ms at 48 kHz, stereo interleaved
	for start := 0; start+window <= len(samples); start += window {
		peak := 0.0
		for _, s := range samples[start : start+window] {
			if a := math.Abs(float64(s)); a > peak {
				peak = a
			}
		}
		if peak < 1e-3 {
			t.Fatalf("roll fell silent at sample %d (peak %g)", start/2, peak)
		}
	}
	if kit.Fault() {
		t.Fatal("kit faulted during roll")
	}
}

func TestTriggerStrokeKinds(t *testing.T) {
	for _, kind := range []seq.StrokeKind{seq.StrokeTap, seq.StrokeAccent, seq.StrokeFlam, seq.StrokeDouble, seq.StrokeBuzz} {
		kit := bindTestKit(t, SD, modeledkit.BandDrumSnare, false)
		kit.TriggerStroke(SD, 110, kind, 0.7)
		peak := renderPeak(kit, 14400)
		if math.IsNaN(peak) || peak < 1e-4 || kit.Fault() {
			t.Fatalf("stroke %s: peak %g fault %v", kind, peak, kit.Fault())
		}
	}
	// A flam's grace contact sounds at once, ahead of the main contact.
	kit := bindTestKit(t, SD, modeledkit.BandDrumSnare, false)
	kit.TriggerStroke(SD, 110, seq.StrokeFlam, 0.7)
	if peak := renderPeak(kit, int(0.015*48000)); peak < 1e-4 {
		t.Fatalf("flam grace silent in first 15 ms (peak %g)", peak)
	}
}

func TestBatteryNoteOffChokesCrashOnly(t *testing.T) {
	crash := bindTestKit(t, CY, modeledkit.BandDrumCrash, false)
	crash.Hit(CY, 110, false)
	_ = renderPeak(crash, 480)
	crash.NoteOff(CY)
	_ = renderPeak(crash, 960) // let the kit DC blocker's own tail decay
	if peak := renderPeak(crash, 480); peak > 1e-3 {
		t.Fatalf("choked crash still sounding (peak %g)", peak)
	}
	orch := bindTestKit(t, CY, modeledkit.BandDrumOrchCrash, false)
	orch.Hit(CY, 110, false)
	_ = renderPeak(orch, 480)
	orch.NoteOff(CY)
	_ = renderPeak(orch, 960)
	if peak := renderPeak(orch, 480); peak > 1e-3 {
		t.Fatalf("choked orch crash still sounding (peak %g)", peak)
	}
	snare := bindTestKit(t, SD, modeledkit.BandDrumSnare, false)
	snare.Hit(SD, 110, false)
	_ = renderPeak(snare, 480)
	snare.NoteOff(SD)
	if peak := renderPeak(snare, 4800); peak < 1e-4 {
		t.Fatalf("snare silenced by NoteOff (peak %g)", peak)
	}
}

func batteryPattern(kit *Kit) []float32 {
	var out []float32
	run := func(frames int) {
		for i := 0; i < frames; i++ {
			l, r := kit.NextStereo()
			out = append(out, l, r)
		}
	}
	kit.Hit(SD, 100, false)
	run(1872) // 39 ms later: a roll hit
	kit.Hit(SD, 90, false)
	run(2400)
	kit.TriggerStroke(SD, 110, seq.StrokeFlam, 0.7)
	run(4800)
	kit.TriggerStroke(SD, 110, seq.StrokeDouble, 0.7)
	run(7200)
	kit.Hit(LT, 100, true)
	run(4800)
	return out
}

func TestBatteryDeterministicAndReset(t *testing.T) {
	mk := func() *Kit {
		kit, err := New(48_000, 31337)
		if err != nil {
			t.Fatal(err)
		}
		if err := kit.BindBattery(SD, modeledkit.BandDrumSnare, -6, 0, true); err != nil {
			t.Fatal(err)
		}
		if err := kit.BindBattery(LT, modeledkit.BandDrumQuad2, -8, 0.25, true); err != nil {
			t.Fatal(err)
		}
		return kit
	}
	a, b := mk(), mk()
	pa, pb := batteryPattern(a), batteryPattern(b)
	if len(pa) != len(pb) {
		t.Fatalf("pattern lengths %d != %d", len(pa), len(pb))
	}
	for i := range pa {
		if math.Float32bits(pa[i]) != math.Float32bits(pb[i]) {
			t.Fatalf("sample %d differs between kits: %v != %v", i, pa[i], pb[i])
		}
	}
	a.Reset()
	pc := batteryPattern(a)
	for i := range pa {
		if math.Float32bits(pa[i]) != math.Float32bits(pc[i]) {
			t.Fatalf("sample %d differs after Reset: %v != %v", i, pa[i], pc[i])
		}
	}
}

func TestBatteryLaneNoAlloc(t *testing.T) {
	kit := bindTestKit(t, SD, modeledkit.BandDrumSnare, true)
	kit.Hit(SD, 100, false)
	_ = renderPeak(kit, 128)
	if n := testing.AllocsPerRun(100, func() { kit.Hit(SD, 100, false) }); n != 0 {
		t.Fatalf("Hit allocated %g times per run", n)
	}
	if n := testing.AllocsPerRun(100, func() { kit.TriggerStroke(SD, 100, seq.StrokeTap, 0.6) }); n != 0 {
		t.Fatalf("TriggerStroke allocated %g times per run", n)
	}
	if n := testing.AllocsPerRun(100, func() {
		for i := 0; i < 64; i++ {
			kit.NextStereo()
		}
	}); n != 0 {
		t.Fatalf("NextStereo allocated %g times per run", n)
	}
	if n := testing.AllocsPerRun(100, func() { kit.NoteOff(SD) }); n != 0 {
		t.Fatalf("NoteOff allocated %g times per run", n)
	}
}

func TestKitCrashNoteOffSmoothChoke(t *testing.T) {
	crash := bindTestKit(t, CY, modeledkit.BandDrumCrash, false)
	crash.Hit(CY, 110, false)
	pre := renderPeak(crash, 480)
	if pre == 0 {
		t.Fatal("crash silent before NoteOff")
	}
	crash.NoteOff(CY)
	// Smooth choke: still ringing (quietly) right after NoteOff, unlike a
	// hard reset, then decayed within 960 frames plus the kit DC tail.
	first := renderPeak(crash, 240)
	if first <= 1e-4 || first > pre*1.05+1e-6 {
		t.Fatalf("choke not smooth: first %.6f pre %.6f", first, pre)
	}
	_ = renderPeak(crash, 720+960) // choke (960) + kit DC blocker tail
	if peak := renderPeak(crash, 480); peak >= 1e-3 {
		t.Fatalf("choked crash still sounding (peak %g)", peak)
	}
	if n := testing.AllocsPerRun(100, func() { crash.NoteOff(CY) }); n != 0 {
		t.Fatalf("NoteOff choke allocated %g times per run", n)
	}
}

func TestKitBatteryRimQuadCrashNoAlloc(t *testing.T) {
	rim := bindTestKit(t, SD, modeledkit.BandDrumRim, false)
	rim.Hit(SD, 110, false)
	if peak := renderPeak(rim, 9600); math.IsNaN(peak) || peak < 1e-4 || rim.Fault() {
		t.Fatalf("rim kit peak %g fault %v", peak, rim.Fault())
	}
	if n := testing.AllocsPerRun(100, func() { rim.Hit(SD, 100, false) }); n != 0 {
		t.Fatalf("rim Hit allocated %g times per run", n)
	}
	quad := bindTestKit(t, LT, modeledkit.BandDrumQuad3, false)
	quad.Hit(LT, 110, false)
	if peak := renderPeak(quad, 9600); math.IsNaN(peak) || peak < 1e-4 || quad.Fault() {
		t.Fatalf("quad kit peak %g fault %v", peak, quad.Fault())
	}
	if n := testing.AllocsPerRun(100, func() {
		for i := 0; i < 64; i++ {
			quad.NextStereo()
		}
	}); n != 0 {
		t.Fatalf("quad NextStereo allocated %g times per run", n)
	}
	crash := bindTestKit(t, CY, modeledkit.BandDrumCrash, false)
	crash.Hit(CY, 110, false)
	_ = renderPeak(crash, 480)
	crash.NoteOff(CY)
	_ = renderPeak(crash, 960+960) // choke (960) + kit DC blocker tail
	if peak := renderPeak(crash, 480); peak >= 1e-3 {
		t.Fatalf("crash kit still sounding after choke (peak %g)", peak)
	}
	if n := testing.AllocsPerRun(100, func() { crash.NoteOff(CY) }); n != 0 {
		t.Fatalf("crash NoteOff allocated %g times per run", n)
	}
}

// TestKitBatteryAccentTapNotPressRoll (v26): Hit(..., accent=true) and a lone
// StrokeAccent must take the tap dynamic curve, not the press-roll path:
// the accented peak separates from a vel=94 tap by at least ~3 dB.
func TestKitBatteryAccentTapNotPressRoll(t *testing.T) {
	soft := bindTestKit(t, SD, modeledkit.BandDrumSnare, false)
	soft.Hit(SD, 94, false)
	softPeak := renderPeak(soft, 4800)
	accent := bindTestKit(t, SD, modeledkit.BandDrumSnare, false)
	accent.Hit(SD, 112, true)
	accentPeak := renderPeak(accent, 4800)
	if softPeak == 0 {
		t.Fatal("v26 soft tap silent")
	}
	sepDB := 20 * math.Log10(accentPeak/softPeak)
	t.Logf("v26 kit accent peak %g vel94 peak %g separation %.2f dB", accentPeak, softPeak, sepDB)
	if sepDB < 2.5 {
		t.Fatalf("v26 kit accent separation %.2f dB want >= 2.5", sepDB)
	}
	// TriggerStroke caps StrokeAccent pressure at 0.68 even when the caller
	// asks for full press, so it cannot masquerade as a buzz roll.
	trig := bindTestKit(t, SD, modeledkit.BandDrumSnare, false)
	trig.TriggerStroke(SD, 112, seq.StrokeAccent, 0.95)
	trigPeak := renderPeak(trig, 4800)
	if trigPeak == 0 || trig.Fault() {
		t.Fatalf("v26 TriggerStroke accent silent/fault peak %g fault %v", trigPeak, trig.Fault())
	}
	if n := testing.AllocsPerRun(100, func() { trig.Hit(SD, 100, true) }); n != 0 {
		t.Fatalf("v26 accent Hit allocated %g times per run", n)
	}
}

// A conductor cutting the band off must not add a second hit to an export.
// Explicitly choking the same cymbal still plays the hand contact.
func TestTransportReleaseIsQuieterThanAPlayedChoke(t *testing.T) {
	for _, role := range []modeledkit.BandDrumRole{modeledkit.BandDrumCrash, modeledkit.BandDrumOrchCrash} {
		stop, grab := bindTestKit(t, CY, role, false), bindTestKit(t, CY, role, false)
		for _, kit := range []*Kit{stop, grab} {
			kit.Hit(CY, 118, true)
			renderPeak(kit, 80000) // a bar at 144 BPM
		}
		stop.ReleaseAll()
		grab.NoteOff(CY)
		quiet, played := renderPeak(stop, 1200), renderPeak(grab, 1200)
		if !(played > 0.001 && quiet < played*0.5) {
			t.Errorf("plate %d: transport peak %g, played choke %g", role, quiet, played)
		}
		if n := testing.AllocsPerRun(100, stop.ReleaseAll); n != 0 {
			t.Fatalf("release allocated %g", n)
		}
	}
}
