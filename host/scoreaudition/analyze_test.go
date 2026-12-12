package scoreaudition

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestDefaultMeterOutputCompatibility(t *testing.T) {
	a := analyze(t, skankMajor)
	data, err := json.Marshal(a.Report)
	if err != nil {
		t.Fatal(err)
	}
	files, err := a.Images()
	if err != nil {
		t.Fatal(err)
	}
	// The pictures are pinned by their pixels (pixelHash). Report and text
	// hashes were updated when TrackReport.BandVsMixDB moved from fixed
	// 125 Hz-2 kHz to each track's own active mixing bands (plus masking_bands
	// and the updated tracks table note). The report hash changed again when
	// the report gained track_measures and each track in_mix_rms_dbfs: no existing
	// value moved (the text hash is unchanged).
	want := map[string]string{
		"report":          "5860ca8c6b8f4c39ada3eb01b0733691c66b3c626f930934e368dc75c620dd6a",
		"text":            "84cb1f72da94063185971b05248f690bcffcef1c38efd3c6cb24b7edf543f46f",
		"spectrogram.png": "293687959e1b647311c52b5ca5c1a8be791cf1ed044bd4da9fcd20575871d1ce",
		"chroma.png":      "1eea1c7529a2b3337f95510a5b27d489818af03cb4abda30fa55c09fd42df63d",
		"rhythm.png":      "b31f7069d87994c85f1c47a36adb41f603338eabbe8849bb5fa15393d3819c67",
		"energy.png":      "2113488701f788225f18fd1f5ab1f5a5e5f4c431b2389b40fae13b6ee8285cfe",
	}
	// The advice work added keys to the report and a final section to the
	// text. Both are removed here, so the hashes above still pin every value
	// that existed before it (TestExistingFieldsUnchanged checks the same on
	// a fixture file).
	text := textOf(a)
	if at := strings.LastIndex(text, "\nadvice"); at >= 0 {
		text = text[:at]
	}
	data = dropKeys(t, data,
		map[string]bool{"advice": true, "key_reading": true, "stereo_mix": true},
		map[string]map[string]bool{"loudness": {"plr_db": true, "crest_factor_db": true}})
	files["report"], files["text"] = data, []byte(text)
	for name, hash := range want {
		got := fmt.Sprintf("%x", sha256.Sum256(files[name]))
		if strings.HasSuffix(name, ".png") {
			got = pixelHash(t, files[name])
		}
		if got != hash {
			t.Errorf("%s hash %s, want %s", name, got, hash)
		}
	}
}

// pixelHash hashes a picture's size and pixels, not its file: the bytes a PNG
// encoder writes differ between Go versions, the pixels do not.
func pixelHash(t *testing.T, data []byte) string {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	b := img.Bounds()
	fmt.Fprintf(h, "%dx%d\n", b.Dx(), b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			h.Write([]byte{c.R, c.G, c.B, c.A})
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func analyze(t *testing.T, source string) *Analysis {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse: %s", d.Error())
		}
	}
	a, err := Analyze(score, Options{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func track(t *testing.T, a *Analysis, id string) TrackReport {
	t.Helper()
	for _, tr := range a.Report.Tracks {
		if tr.ID == id {
			return tr
		}
	}
	t.Fatalf("no track %s", id)
	return TrackReport{}
}

func TestSkankMajor(t *testing.T) {
	a := analyze(t, skankMajor)
	t.Logf("%s", textOf(a))
	if got := a.Report.HeardKey[0].Key; got != "C major" {
		t.Errorf("heard key %s, want C major", got)
	}
	for _, id := range []string{"guitar", "piano"} {
		tr := track(t, a, id)
		best := 0
		for s, v := range tr.Rhythm {
			if v > tr.Rhythm[best] {
				best = s
			}
		}
		if best%4 != 2 {
			t.Errorf("%s rhythm %v peaks at slot %d, want an offbeat (3, 7, 11, 15)", id, tr.Rhythm, best+1)
		}
		var off, on float64
		for s, v := range tr.Rhythm {
			if s%4 == 2 {
				off += v
			} else {
				on += v
			}
		}
		if off < 3*on {
			t.Errorf("%s offbeat weight %.2f vs other %.2f", id, off, on)
		}
	}
	for _, b := range a.Report.Bars {
		if b.Masked {
			t.Errorf("bar %d masked at %.1f dB", b.Bar, b.AudibilityDB)
		}
		if b.Match != "agree" {
			t.Errorf("bar %d written %s heard %s: %s", b.Bar, b.Written, b.Heard, b.Match)
		}
	}
}

func TestHornsMinor(t *testing.T) {
	a := analyze(t, hornsMinor)
	t.Logf("%s", textOf(a))
	if got := a.Report.HeardKey[0].Key; !strings.HasSuffix(got, "minor") {
		t.Errorf("heard key %s, want a minor key", got)
	}
	if a.Report.MaskedBars != 0 {
		t.Errorf("%d horn bars masked", a.Report.MaskedBars)
	}
	horns, skank := track(t, a, "horns"), track(t, a, "skank")
	if horns.EnergySharePct < 60 || horns.LevelVsLoudestDB != 0 {
		t.Errorf("horns share %.1f%%, vs loudest %.1f dB", horns.EnergySharePct, horns.LevelVsLoudestDB)
	}
	if horns.Decay20Ms < 500 || !horns.Decay20LowerBound {
		t.Errorf("horn decay20 %.0f ms (lower bound %v), want long", horns.Decay20Ms, horns.Decay20LowerBound)
	}
	if skank.Decay20Ms >= horns.Decay20Ms {
		t.Errorf("skank decay20 %.0f should be under horn %.0f", skank.Decay20Ms, horns.Decay20Ms)
	}
}

func TestDecay20ShortAndLong(t *testing.T) {
	a := analyze(t, noteLengths)
	t.Logf("%s", textOf(a))
	stab, drone := track(t, a, "stab"), track(t, a, "drone")
	if stab.Decay20Ms > 120 {
		t.Errorf("stab decay20 %.0f ms, want short", stab.Decay20Ms)
	}
	if drone.Decay20Ms < 1000 || !drone.Decay20LowerBound {
		t.Errorf("drone decay20 %.0f ms (lower bound %v), want long", drone.Decay20Ms, drone.Decay20LowerBound)
	}
}

func TestMaskedPartFlagged(t *testing.T) {
	a := analyze(t, maskedPart)
	t.Logf("%s", textOf(a))
	if a.Report.MaskedBars != len(a.Report.Bars) {
		t.Errorf("%d of %d bars masked, want all", a.Report.MaskedBars, len(a.Report.Bars))
	}
	for _, b := range a.Report.Bars {
		if !b.Masked || b.Written == "" || b.AudibilityDB > maskedBelowDB {
			t.Errorf("bar %d: %+v", b.Bar, b)
		}
	}
}

// A drum-heavy mix whose pitched part plays the written chords: the harmony
// is right but hard to hear, so the bars read agree and MASKED, never DISAGREE.
func TestDrumHeavyCorrectHarmonyIsMaskedNotDisagree(t *testing.T) {
	a := analyze(t, drumHeavy)
	t.Logf("%s", textOf(a))
	if a.Report.MaskedBars != len(a.Report.Bars) {
		t.Errorf("%d of %d bars masked, want all", a.Report.MaskedBars, len(a.Report.Bars))
	}
	for _, b := range a.Report.Bars {
		if b.Match != "agree" || !b.Masked {
			t.Errorf("bar %d written %s heard %s match %s masked %v (%.1f dB)", b.Bar, b.Written, b.Heard, b.Match, b.Masked, b.AudibilityDB)
		}
	}
	if got := a.Report.HeardKey[0].Key; got != "F major" {
		t.Errorf("heard key %s, want F major (from the pitched stems)", got)
	}
	if a.Report.AudibilityDB > maskedBelowDB {
		t.Errorf("overall audibility %.1f dB", a.Report.AudibilityDB)
	}
}

func TestFirstAcidHeardFromPitchedStems(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "examples", "first-acid.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	a := analyze(t, string(source))
	t.Logf("%s", textOf(a))
	found := false
	for _, k := range a.Report.HeardKey {
		found = found || k.Key == "A minor"
	}
	if !found {
		t.Errorf("A minor is not in the heard key %+v", a.Report.HeardKey)
	}
	if a.Report.Mismatches != 0 {
		t.Errorf("%d bars disagree, want 0 (the written harmony is played)", a.Report.Mismatches)
	}
	if len(a.Report.FullMixKey) != 3 || a.Report.FullMixKey[0].Key == "A minor" {
		t.Errorf("full mix key %+v: expected drums to pull it away from A minor", a.Report.FullMixKey)
	}
	if bass := track(t, a, "bass"); !bass.Masked || bass.LevelVsLoudestDB > -20 {
		t.Errorf("bass %+v should be masked and far under the drums", bass)
	}
}

func TestSwingGroupedByValue(t *testing.T) {
	a := analyze(t, swungTwoPatterns)
	g := a.Report.Score.Swing
	if len(g) != 1 || g[0].SwingPercent != 60 || strings.Join(g[0].Tracks, ",") != "high,low" || len(g[0].Patterns) != 2 {
		t.Errorf("swing groups %+v", g)
	}
	if text := textOf(a); !strings.Contains(text, "swing 60%: high, low") {
		t.Errorf("text lacks grouped swing line:\n%s", text)
	}
}

func TestShuffleSwungSlots(t *testing.T) {
	a := analyze(t, shuffle)
	t.Logf("%s", textOf(a))
	tr := track(t, a, "ticks")
	if tr.SwingPercent != 66 {
		t.Errorf("swing %v, want 66", tr.SwingPercent)
	}
	for s := 0; s < 16; s++ {
		if s%2 == 1 && tr.Rhythm[s] < 0.6 {
			t.Errorf("swung slot %d strength %.2f: %v", s+1, tr.Rhythm[s], tr.Rhythm)
		}
		if s%2 == 0 && tr.Rhythm[s] > 0.4 {
			t.Errorf("straight slot %d strength %.2f: %v", s+1, tr.Rhythm[s], tr.Rhythm)
		}
	}
	if len(a.Report.Score.Swing) != 1 || a.Report.Score.Swing[0].Patterns[0] != "swung" {
		t.Errorf("swing facts %+v", a.Report.Score.Swing)
	}
}

func TestRangeSelection(t *testing.T) {
	score, _ := notation.Parse([]byte(skankMajor))
	a, err := Analyze(score, Options{From: 1, Bars: 2, TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Report.Bars) != 2 || a.Report.Bars[0].Bar != 2 || a.Report.Bars[0].Written != "F" {
		t.Errorf("bars %+v", a.Report.Bars)
	}
}

func TestDeterministic(t *testing.T) {
	var jsons, pngs [2][]byte
	for i := range jsons {
		a := analyze(t, skankMajor)
		j, err := json.Marshal(a.Report)
		if err != nil {
			t.Fatal(err)
		}
		jsons[i] = j
		imgs, err := a.Images()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"spectrogram.png", "chroma.png", "rhythm.png"} {
			pngs[i] = append(pngs[i], imgs[name]...)
			if !bytes.HasPrefix(imgs[name], []byte("\x89PNG")) {
				t.Errorf("%s is not a PNG", name)
			}
		}
	}
	if !bytes.Equal(jsons[0], jsons[1]) {
		t.Error("JSON differs between runs")
	}
	if !bytes.Equal(pngs[0], pngs[1]) {
		t.Error("PNG bytes differ between runs")
	}
}

func textOf(a *Analysis) string {
	var b bytes.Buffer
	a.Report.WriteText(&b)
	return b.String()
}

func TestMeteredAuditionBarAndDefaultJSON(t *testing.T) {
	source := `cicada 2
meter 3/4
tempo 120
track bass acid {}
pattern riff { . . . . . . . . . . . . c3 . . . . . . . . . . . }
scene a { bass = riff }
song { a*8 }
`
	a := analyze(t, source)
	tr := track(t, a, "bass")
	if len(tr.Rhythm) != 12 || tr.Rhythm[0] == 0 {
		t.Fatalf("3/4 rhythm should place the bar 2 onset at slot 1: %v", tr.Rhythm)
	}
	if len(a.Report.Bars) < 2 || a.Report.Bars[1].Bar != 2 || len(a.Report.Bars[1].WrittenNotes) == 0 {
		t.Fatalf("bar 2: %+v", a.Report.Bars)
	}
	if !strings.Contains(textOf(a), "step 1-12 (swing)") {
		t.Fatal("text rhythm heading does not follow meter")
	}
	img, scaled := a.chromaImage(0, 1, 10000)
	if scaled || img.Bounds().Dx() != 12*chromaCell {
		t.Fatalf("3/4 chroma dimensions: %v scaled=%v", img.Bounds(), scaled)
	}
	img, _ = a.chromaImage(0, 2, 10000)
	if got := img.NRGBAAt(12*chromaCell, 0); got.R != 255 || got.G != 255 || got.B != 255 {
		t.Fatalf("missing bar line at 3/4 boundary: %v", got)
	}
	if len(a.Report.Loudness.ShortTermPerBeatLUFS) != 24 {
		t.Fatalf("3/4 beat measurements: %d", len(a.Report.Loudness.ShortTermPerBeatLUFS))
	}
	files, pictures, err := a.Pictures(400)
	if err != nil {
		t.Fatal(err)
	}
	var pages []string
	for _, p := range pictures {
		if p.Kind == "rhythm" && p.Width != 12*24 {
			t.Errorf("rhythm width %d", p.Width)
		}
		if strings.HasPrefix(p.File, "chroma-bars-") {
			pages = append(pages, fmt.Sprintf("%d-%d:%d", p.FromBar, p.ToBar, p.Width))
		}
	}
	if got := strings.Join(pages, " "); got != "1-4:144 5-8:144" {
		t.Errorf("pages %s", got)
	}
	energy, err := png.Decode(bytes.NewReader(files["energy.png"]))
	if err != nil {
		t.Fatal(err)
	}
	for b := 1; b < 8; b++ {
		x := b * 3 * a.rate / 2 * energy.Bounds().Dx() / a.mixLen
		want := color.RGBA{36, 36, 44, 255}
		if b%4 == 0 {
			want = color.RGBA{64, 64, 72, 255}
		}
		if got := color.RGBAModel.Convert(energy.At(x, 17)).(color.RGBA); got != want {
			t.Errorf("energy bar %d at %d: %v want %v", b+1, x, got, want)
		}
	}
	plain := analyze(t, strings.Replace(source, "meter 3/4\n", "", 1))
	data, err := json.Marshal(plain.Report)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"ticks_per_bar"`)) || bytes.Contains(data, []byte(`"meter"`)) {
		t.Fatalf("default meter fields: %s", data)
	}
}

func TestSevenEightAuditionGrouping(t *testing.T) {
	a := analyze(t, `cicada 2
meter 7/8 2+2+3
tempo 120
track bass acid {}
pattern riff { c3 . . . . . . . . . . . . . }
scene a { bass = riff }
song { a*1 }
`)
	tr := track(t, a, "bass")
	if len(tr.Rhythm) != 14 || len(a.Report.Loudness.ShortTermPerBeatLUFS) != 7 {
		t.Fatalf("rhythm %d beats %d", len(tr.Rhythm), len(a.Report.Loudness.ShortTermPerBeatLUFS))
	}
	row := rhythmRow(tr.Rhythm, a.Report.rhythmGroups)
	if parts := strings.Fields(row); len(parts) != 3 || len([]rune(parts[0])) != 4 || len([]rune(parts[1])) != 4 || len([]rune(parts[2])) != 6 || !strings.Contains(textOf(a), row) {
		t.Errorf("rhythm row %q", row)
	}
	b := analyze(t, `cicada 2
meter 6/8
tempo 120
track bass acid {}
pattern riff { c3 . . . . . . . . . . . }
scene a { bass = riff }
song { a*1 }
`)
	parts := strings.Fields(rhythmRow(track(t, b, "bass").Rhythm, b.Report.rhythmGroups))
	if len(parts) != 6 {
		t.Fatalf("6/8 beat groups %v", parts)
	}
	for _, part := range parts {
		if len([]rune(part)) != 2 {
			t.Errorf("6/8 beat group %q", part)
		}
	}
}

func TestShortBarHeldNoteSounds(t *testing.T) {
	a := analyze(t, `cicada 2
meter 2/4
tempo 240
instrument tone { voice mono { out = sine(pitch) * adsr(gate, 5ms, 10ms, 1, 10ms) * velocity * 0.05 } }
track bed tone {}
pattern held notes { gate = 100% a3 - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - }
scene first { bed = held }
song { first*4 }
`)
	tr := track(t, a, "bed")
	if tr.ActiveBars != 4 {
		t.Errorf("active bars %d", tr.ActiveBars)
	}
	if len(tr.Sounding) < 4 || !tr.Sounding[1] || !tr.Sounding[2] || !tr.Sounding[3] || len(tr.SoundingSpans) != 1 || tr.SoundingSpans[0] != (BarSpan{1, 4}) {
		t.Errorf("sounding %v spans %v", tr.Sounding, tr.SoundingSpans)
	}
	for _, b := range a.Report.Bars[1:4] {
		if b.Sounding == nil || len(*b.Sounding) != 1 || (*b.Sounding)[0] != "bed" {
			t.Errorf("bar %d sounding %v", b.Bar, b.Sounding)
		}
	}
	if !strings.Contains(textOf(a), "████") {
		t.Error("activity row does not show four sounding bars")
	}
}

// A bar longer than the grace keeps the whole grace, whatever the meter (the
// shortest 4/4 bar, 0.8 s at 300 BPM, is one). A bar no longer than the grace
// tests its second half, so the window is never empty.
func TestGraceEndDependsOnTheBarLengthAlone(t *testing.T) {
	for _, c := range []struct{ lo, hi, grace, want int }{
		{0, 800, 500, 500},   // longer than the grace: unchanged
		{0, 501, 500, 500},   // just longer
		{0, 500, 500, 250},   // as long as the grace: its middle
		{100, 400, 500, 250}, // shorter: its middle
	} {
		if got := graceEnd(c.lo, c.hi, c.grace); got != c.want {
			t.Errorf("graceEnd(%d, %d, %d) = %d, want %d", c.lo, c.hi, c.grace, got, c.want)
		}
	}
}

// Sub-bass (~49 Hz), midrange chords, and crisp hats (~7.5+ kHz) each dominate
// their own spectral register so none is falsely flagged as masked, while a
// quiet (-22 dB) track in the same register is flagged as masked.
func TestRegisterAwareMasking(t *testing.T) {
	source := `cicada 2
title "Registers"
tempo 120
key c major
seed 1

instrument subbass {
  voice mono {
    out = sine(pitch) * adsr(gate, 5ms, 10ms, 1, 20ms) * velocity * 0.5
  }
}
instrument pad {
  voice poly {
    out = lowpass(saw(pitch), 1800Hz) * adsr(gate, 10ms, 40ms, 0.8, 50ms) * velocity * 0.25
  }
}
instrument hat {
  voice mono {
    out = highpass(noise(), 6500Hz) * env(gate, 45ms) * velocity * 0.5
  }
}

track sub subbass {}
track chords pad {}
track hats hat {}
track quiet_sub subbass { level = -22dB }

pattern bassline notes {
  gate = 100%
  g1 - - - - - - - - - - - - - - -
}
pattern triad notes {
  [c4 e4 g4] - - - - - - - - - - - - - - -
}
pattern ticks notes {
  c5 . c5 . c5 . c5 . c5 . c5 . c5 . c5 .
}
scene groove {
  sub = bassline
  chords = triad
  hats = ticks
  quiet_sub = bassline
}
song { groove*2 }
`
	a := analyze(t, source)
	t.Logf("%s", textOf(a))
	for _, id := range []string{"sub", "chords", "hats"} {
		tr := track(t, a, id)
		if tr.Silent {
			t.Fatalf("%s unexpectedly silent: %+v", id, tr)
		}
		if tr.Masked {
			t.Errorf("%s marked masked (band_vs_mix_db=%.1f, bands=%v)", id, tr.BandVsMixDB, tr.MaskingBands)
		}
		if len(tr.MaskingBands) == 0 {
			t.Errorf("%s missing masking_bands", id)
		}
	}
	if sub := track(t, a, "sub"); !slices.Contains(sub.MaskingBands, "low") {
		t.Errorf("sub masking_bands=%v, want low", sub.MaskingBands)
	}
	if hats := track(t, a, "hats"); !slices.Contains(hats.MaskingBands, "air") {
		t.Errorf("hats masking_bands=%v, want air", hats.MaskingBands)
	}
	quietSub := track(t, a, "quiet_sub")
	if quietSub.Silent {
		t.Fatalf("quiet_sub unexpectedly silent: %+v", quietSub)
	}
	if !quietSub.Masked || quietSub.BandVsMixDB >= maskedBelowDB {
		t.Errorf("quiet_sub should be masked in sub/low register: band_vs_mix_db=%.1f masked=%v bands=%v", quietSub.BandVsMixDB, quietSub.Masked, quietSub.MaskingBands)
	}
}

// Sustained chorus/ensemble instruments holding a chord over 2 bars must not
// inflate OnsetsPerBar from LFO modulation ripples.
func TestSustainedPadAndStringsOnsetsNotInflated(t *testing.T) {
	source := `cicada 2
title "Sustained Chorus"
tempo 108
key c major
seed 61006

track pad soft_pad {
  level = 0dB
  voices = 8
}
track strings string_machine {
  level = 0dB
  voices = 8
}
pattern held notes {
  gate = 100%
  [c4 e4 g4 b4] - - - - - - - - - - - - - - -
  - - - - - - - - - - - - - - - -
}
scene s {
  pad = held
  strings = held
}
song { s*2 }
`
	a := analyze(t, source)
	t.Logf("%s", textOf(a))
	if a.Report.Score.Bars != 2 {
		t.Fatalf("bars=%d, want 2", a.Report.Score.Bars)
	}
	for _, id := range []string{"pad", "strings"} {
		tr := track(t, a, id)
		if tr.Silent {
			t.Fatalf("%s unexpectedly silent", id)
		}
		if tr.OnsetsPerBar > 2.0 {
			t.Errorf("%s onsets_per_bar=%.2f (onsets=%d), want <= 2.0", id, tr.OnsetsPerBar, tr.Onsets)
		}
	}
}

func TestPickPeaksSuppressesModulationAndEnforcesRefractoryWindow(t *testing.T) {
	// 48 kHz / 256 hop = 187.5 frames/s.
	// Real sharp onset at frame 10, smooth chorus-like modulation swell
	// over frames 60..160 (rising/falling smoothly so localMean tracks it),
	// and two close transients at frames 200 (weaker) and 203 (stronger, 16 ms apart).
	env := make([]float64, 240)
	env[10] = 10.0
	env[11] = 4.0
	for i := 60; i <= 160; i++ {
		phase := float64(i-60) / 100.0
		// Smooth raised-cosine envelope peaking near 5.0 (> 0.3*top = 3.0) with slight ripple.
		swell := 5.0 * 0.5 * (1 - math.Cos(2*math.Pi*phase))
		env[i] = swell + 0.15*float64(i%2)*swell/5.0
	}
	env[200] = 6.0
	env[203] = 8.0

	got := pickPeaks(env, 48000)
	want := []int{10, 203}
	if !slices.Equal(got, want) {
		t.Fatalf("pickPeaks = %v, want %v", got, want)
	}
}
