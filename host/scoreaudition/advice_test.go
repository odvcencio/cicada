package scoreaudition

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"
)

func fptr(v float64) *float64 { return &v }

// adviceCodesGolden is the stable list of advice codes. Add a code to the
// end of its row's position and to this list together; never rename one.
var adviceCodesGolden = []string{
	"true_peak_high", "short_term_hot", "density_low_crest", "density_plr",
	"range_flat", "low_end_not_mono", "width_narrow", "width_wide",
	"mud_vs_target", "repeat_long_run", "energy_step_flat", "key_relative",
	"key_different",
}

func codesOf(advice []Advice) []string {
	out := []string{}
	for _, a := range advice {
		out = append(out, a.Code)
	}
	return out
}

// everyAdviceReport is a report that crosses every threshold but one of the
// two width thresholds and the key_different relation.
func everyAdviceReport(width float64, relation string) *Report {
	r := &Report{
		Score: Facts{FromBar: 1, Bars: 40}, windowS: 80,
		Loudness: &LoudnessReport{
			IntegratedLUFS: fptr(-9), TruePeakDBTP: -0.5, MaxShortTermLUFS: fptr(-8),
			ShortTermPerBarLUFS: []*float64{nil, fptr(-9), fptr(-8.2), fptr(-8.4)},
			CrestFactorDB:       fptr(4), PLRDB: fptr(6), LoudnessRangeLU: fptr(2),
			LoudestSectionIndex: new(int),
		},
		StereoMix: &StereoMixReport{LowSideVsMidDB: fptr(-10), SideVsMidLU: fptr(width)},
		Reference: &ReferenceComparison{Bands: []ReferenceBandDelta{{Band: "bass", TiltDeltaDB: 9}, {Band: "low_mid", TiltDeltaDB: 5}}},
		Tracks: []TrackReport{
			{ID: "pad", LongestSameRun: 16, longestRunStart: 2},
			{ID: "arp", LongestSameRun: 20, longestRunStart: 0},
			{ID: "kit", LongestSameRun: 15},
		},
		Sections: []SectionReport{
			{Name: "verse", FromBar: 1, ToBar: 8, IntegratedLUFS: fptr(-10)},
			{Name: "chorus", FromBar: 9, ToBar: 16, IntegratedLUFS: fptr(-9.5)},
		},
		KeyReading: &KeyReading{Written: "A minor", Heard: "C major", Relation: relation, Agrees: relation != "different", InScaleShare: 0.5},
	}
	*r.Loudness.LoudestSectionIndex = 1
	return r
}

func TestAdviceCodesAreStable(t *testing.T) {
	if !reflect.DeepEqual(adviceCodes, adviceCodesGolden) {
		t.Fatalf("adviceCodes %v differ from the golden list %v", adviceCodes, adviceCodesGolden)
	}
	target := &GenreTarget{Name: "lofi"}
	wide := buildAdvice(everyAdviceReport(-3, "relative"), target)
	narrow := buildAdvice(everyAdviceReport(-14, "different"), target)
	seen := map[string]bool{}
	for _, advice := range [][]Advice{wide, narrow} {
		last := -1
		for _, a := range advice {
			seen[a.Code] = true
			at := slicesIndex(adviceCodesGolden, a.Code)
			if at < 0 || at < last {
				t.Errorf("code %s is unknown or out of order in %v", a.Code, codesOf(advice))
			}
			last = at
		}
	}
	for _, code := range adviceCodesGolden {
		if !seen[code] {
			t.Errorf("no report produced %s", code)
		}
	}
	if got := codesOf(wide); strings.Join(got, " ") != "true_peak_high short_term_hot density_low_crest density_plr range_flat low_end_not_mono width_wide mud_vs_target repeat_long_run repeat_long_run energy_step_flat key_relative" {
		t.Errorf("wide codes: %v", got)
	}
	// Repeats sort by track name, and the bar is the run's first bar.
	var repeats []Advice
	for _, a := range wide {
		if a.Code == "repeat_long_run" {
			repeats = append(repeats, a)
		}
	}
	if repeats[0].Where.Track != "arp" || repeats[0].Where.Bar != 1 || repeats[1].Where.Track != "pad" || repeats[1].Where.Bar != 3 {
		t.Errorf("repeat order or bars: %+v %+v", repeats[0].Where, repeats[1].Where)
	}
	for _, a := range append(wide, narrow...) {
		switch a.Source {
		case "sourced", "derived", "convention":
		default:
			t.Errorf("%s has source %q", a.Code, a.Source)
		}
		urlWanted := a.SourceRef != ""
		if urlWanted != (a.SourceURL != "") || (urlWanted && !strings.HasPrefix(a.SourceURL, "https://")) {
			t.Errorf("%s: source_ref %q, source_url %q", a.Code, a.SourceRef, a.SourceURL)
		}
		if a.Severity != "info" && a.Severity != "warn" {
			t.Errorf("%s severity %q", a.Code, a.Severity)
		}
		if a.Code == "key_relative" && (a.Measured != nil || a.Threshold != nil || a.Unit != "") {
			t.Errorf("%s is a category and carries a measure: %+v", a.Code, a)
		}
	}
	// The true peak limit is 2 dB under full scale above -14 LUFS.
	if a := wide[0]; a.Threshold.Value != -2 || !strings.Contains(a.Message, "-2 dBTP or lower") {
		t.Errorf("true_peak_high: %+v", a)
	}
	quiet := everyAdviceReport(-3, "same")
	quiet.Loudness.IntegratedLUFS = fptr(-16)
	quiet.Loudness.TruePeakDBTP = -1.5
	if got := codesOf(buildAdvice(quiet, nil)); got[0] != "short_term_hot" {
		t.Errorf("a -1.5 dBTP peak at -16 LUFS is allowed; got %v", got)
	}
	// The short-term advice names the bar with the highest per-bar value.
	if a := wide[1]; a.Where == nil || a.Where.Bar != 3 || !strings.Contains(a.Message, "at bar 3") {
		t.Errorf("short_term_hot: %+v", a)
	}
}

func slicesIndex(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

func TestAdviceSkipsBadMeasures(t *testing.T) {
	r := everyAdviceReport(-3, "relative")
	nan, inf := math.NaN(), math.Inf(1)
	r.Loudness.TruePeakDBTP = nan
	r.Loudness.MaxShortTermLUFS = fptr(inf)
	r.Loudness.CrestFactorDB = fptr(nan)
	r.Loudness.PLRDB = nil
	r.Loudness.LoudnessRangeLU = fptr(math.Inf(-1))
	r.StereoMix = &StereoMixReport{LowSideVsMidDB: fptr(nan), SideVsMidLU: fptr(inf)}
	r.Reference.Bands[1].TiltDeltaDB = inf
	r.Sections[0].IntegratedLUFS = fptr(nan)
	got := codesOf(buildAdvice(r, &GenreTarget{Name: "lofi"}))
	if want := "repeat_long_run repeat_long_run key_relative"; strings.Join(got, " ") != want {
		t.Errorf("got %v, want %s", got, want)
	}
	if a := buildAdvice(nil, nil); a == nil || len(a) != 0 {
		t.Errorf("nil report: %#v", a)
	}
	if a := buildAdvice(&Report{}, nil); a == nil || len(a) != 0 {
		t.Errorf("empty report: %#v", a)
	}
}

func sineStereo(rate int, seconds float64, amp float64, hz float64, left, right bool) stereo {
	n := int(seconds * float64(rate))
	s := stereo{L: make([]float32, n), R: make([]float32, n)}
	for i := range n {
		v := float32(amp * math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))
		if left {
			s.L[i] = v
		}
		if right {
			s.R[i] = v
		}
	}
	return s
}

func TestLowSideMeasure(t *testing.T) {
	const rate = 48000
	left := measureStereoMix(sineStereo(rate, 3, 0.5, 60, true, false), rate)
	if left == nil || left.LowSideVsMidDB == nil || math.Abs(*left.LowSideVsMidDB) > 0.5 {
		t.Fatalf("60 Hz in the left channel only: %+v", left)
	}
	both := measureStereoMix(sineStereo(rate, 3, 0.5, 60, true, true), rate)
	if both != nil {
		t.Errorf("identical channels: %+v, want nothing", both)
	}
	// A side signal above the corner does not count, and a quiet low mid is left out.
	high := measureStereoMix(sineStereo(rate, 3, 0.5, 5000, true, false), rate)
	if high != nil && high.LowSideVsMidDB != nil {
		t.Errorf("5 kHz is not low end: %+v", high)
	}
	quiet := measureStereoMix(sineStereo(rate, 3, 0.0002, 60, true, false), rate)
	if quiet != nil && quiet.LowSideVsMidDB != nil {
		t.Errorf("a low mid under -70 dBFS: %+v", quiet)
	}
}

func noiseStereo(rate int, seconds float64, amp float64, identical bool) stereo {
	rng := rand.New(rand.NewSource(7))
	n := int(seconds * float64(rate))
	s := stereo{L: make([]float32, n), R: make([]float32, n)}
	for i := range n {
		s.L[i] = float32(amp * (2*rng.Float64() - 1))
		s.R[i] = float32(amp * (2*rng.Float64() - 1))
		if identical {
			s.R[i] = s.L[i]
		}
	}
	return s
}

func TestSideVsMid(t *testing.T) {
	const rate = 48000
	r := measureStereoMix(noiseStereo(rate, 5, 0.2, false), rate)
	if r == nil || r.SideVsMidLU == nil || math.Abs(*r.SideVsMidLU) > 1 {
		t.Fatalf("independent noise: %+v", r)
	}
	if r := measureStereoMix(noiseStereo(rate, 5, 0.2, true), rate); r != nil {
		t.Errorf("identical channels: %+v, want nothing", r)
	}
}

func TestPLRAndCrest(t *testing.T) {
	const rate = 48000
	sine := sineStereo(rate, 4, math.Pow(10, -6.0/20), 997, true, true)
	ml, err := measureMixLoudness(sine, rate, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	l := ml.report
	if l == nil || l.CrestFactorDB == nil || math.Abs(*l.CrestFactorDB-3.01) > 0.05 {
		t.Fatalf("crest of a -6 dBFS sine: %+v", l)
	}
	if l.PLRDB == nil || l.IntegratedLUFS == nil || math.Abs(*l.PLRDB-(l.TruePeakDBTP-*l.IntegratedLUFS)) > 0.11 {
		t.Errorf("plr %v, true peak %v, integrated %v", l.PLRDB, l.TruePeakDBTP, l.IntegratedLUFS)
	}
	silent := stereo{L: make([]float32, rate), R: make([]float32, rate)}
	ml, err = measureMixLoudness(silent, rate, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if l := ml.report; l != nil && (l.PLRDB != nil || l.CrestFactorDB != nil) {
		t.Errorf("silent mix: plr %v crest %v", l.PLRDB, l.CrestFactorDB)
	}
}

func TestKeyReading(t *testing.T) {
	cases := []struct{ written, heard, want string }{
		{"A minor", "C major", "relative"},
		{"D dorian", "A minor", "relative"},
		{"A minor", "A major", "different"},
		{"C major", "C major", "same"},
		{"A minor", "A minor", "same"},
		{"C major", "A minor", "relative"},
		{"F lydian", "C major", "relative"},
		{"B locrian", "C major", "relative"},
		{"E phrygian", "C major", "relative"},
		{"G mixo", "C major", "relative"},
		{"A majpent", "A major", "same"},
		{"C blues", "Eb major", "relative"},
		{"A melodic", "C major", "relative"},
		{"A minor", "E minor", "different"},
	}
	for _, c := range cases {
		got, ok := relateKeys(c.written, c.heard)
		if !ok || got != c.want {
			t.Errorf("%s against %s: %q (ok %t), want %s", c.written, c.heard, got, ok, c.want)
		}
		// All energy outside the written key: agreement follows the relation.
		k := readKey(c.written, []keyGuess{{Key: c.heard, Score: 0.9}}, outsideChroma(t, c.written))
		if k == nil || k.Relation != c.want || k.Agrees != (c.want != "different") || k.Written != c.written || k.Heard != c.heard || k.InScaleShare != 0 {
			t.Errorf("%s against %s: reading %+v", c.written, c.heard, k)
		}
	}
	if _, ok := relateKeys("A weird", "C major"); ok {
		t.Error("an unknown scale parsed")
	}
	if k := readKey("A minor", []keyGuess{{Key: "C major", Score: 0}}, outsideChroma(t, "A minor")); k != nil {
		t.Errorf("no pitched sound: %+v", k)
	}
	if k := readKey("A minor", nil, outsideChroma(t, "A minor")); k != nil {
		t.Errorf("no key guess: %+v", k)
	}
}

func TestAdviceNeverFails(t *testing.T) {
	a := analyze(t, `cicada 2
tempo 120
key a minor
track bass acid {}
pattern quiet { . . . . . . . . . . . . . . . . }
scene a { bass = quiet }
song { a*2 }
`)
	if a.Report.Advice == nil || len(a.Report.Advice) != 0 {
		t.Errorf("silent score advice: %#v", a.Report.Advice)
	}
	data, err := json.Marshal(a.Report)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"advice":[]`)) {
		t.Errorf("advice is not an empty array in %s", data)
	}
	if !strings.Contains(textOf(a), "advice: none") {
		t.Error("the text report has no 'advice: none' line")
	}
}

func TestRepeatRunStartsAtItsFirstBar(t *testing.T) {
	a := analyzeWith(t, alternateLow, Options{})
	if got := track(t, a, "steady"); got.LongestSameRun != 8 || got.longestRunStart != 0 {
		t.Errorf("steady: run %d from index %d, want 8 from 0", got.LongestSameRun, got.longestRunStart)
	}
	if got := track(t, a, "one"); got.LongestSameRun != 3 || got.longestRunStart != 2 {
		t.Errorf("one: run %d from index %d, want 3 from 2", got.LongestSameRun, got.longestRunStart)
	}
	// Eight identical bars are under 16: no repeat advice.
	for _, adv := range a.Report.Advice {
		if adv.Code == "repeat_long_run" {
			t.Errorf("unexpected %+v", adv)
		}
	}
}

// dropKeys rebuilds a compact JSON object without the named keys; nested
// names the keys to drop inside a child object.
func dropKeys(t *testing.T, raw []byte, drop map[string]bool, nested map[string]map[string]bool) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not an object: %v %v", tok, err)
	}
	var parts [][]byte
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		key := keyTok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			t.Fatal(err)
		}
		if drop[key] {
			continue
		}
		if inner, ok := nested[key]; ok {
			value = dropKeys(t, value, inner, nil)
		}
		name, _ := json.Marshal(key)
		parts = append(parts, append(append(name, ':'), value...))
	}
	return append(append([]byte{'{'}, bytes.Join(parts, []byte{','})...), '}')
}

// TestExistingFieldsUnchanged proves the new fields are additions. The
// fixture is the JSON of the skankMajor audition written by the code before
// advice existed; removing the new keys from today's JSON must give it back
// byte for byte.
func TestExistingFieldsUnchanged(t *testing.T) {
	want, err := os.ReadFile("testdata/skank-major-before.json")
	if err != nil {
		t.Fatal(err)
	}
	a := analyze(t, skankMajor)
	got, err := json.Marshal(a.Report)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"advice":`)) {
		t.Fatal("the new document has no advice key")
	}
	stripped := dropKeys(t, got,
		map[string]bool{"advice": true, "key_reading": true, "stereo_mix": true},
		map[string]map[string]bool{"loudness": {"plr_db": true, "crest_factor_db": true}})
	if !bytes.Equal(stripped, want) {
		i := 0
		for i < len(stripped) && i < len(want) && stripped[i] == want[i] {
			i++
		}
		lo := max(0, i-60)
		t.Fatalf("JSON differs from the fixture at byte %d:\n got  ...%s\n want ...%s", i, stripped[lo:min(len(stripped), i+60)], want[lo:min(len(want), i+60)])
	}
	if a.Report.Schema != "cicada.audition.v1" || a.Report.Format != "cicada.audition/1" {
		t.Errorf("schema strings changed: %s %s", a.Report.Schema, a.Report.Format)
	}
}

// outsideChroma puts all energy on one pitch class outside the written key.
func outsideChroma(t *testing.T, written string) (c [12]float64) {
	t.Helper()
	tonic, _, ok := parseKey(written)
	if !ok {
		t.Fatalf("key %s does not parse", written)
	}
	set, _ := scalePitchClasses(tonic, strings.Fields(strings.ToLower(written))[1])
	for pc := range set {
		if !set[pc] {
			c[pc] = 1
			return c
		}
	}
	t.Fatalf("%s has every pitch class", written)
	return c
}

func TestScalePitchClasses(t *testing.T) {
	// Each scale on C, as semitones above C.
	want := map[string][]int{
		"major":    {0, 2, 4, 5, 7, 9, 11},
		"majpent":  {0, 2, 4, 5, 7, 9, 11},
		"minor":    {0, 2, 3, 5, 7, 8, 10},
		"pent":     {0, 2, 3, 5, 7, 8, 10},
		"blues":    {0, 2, 3, 5, 7, 8, 10},
		"harmonic": {0, 2, 3, 5, 7, 8, 10, 11},
		"melodic":  {0, 2, 3, 5, 7, 8, 9, 10, 11},
		"dorian":   {0, 2, 3, 5, 7, 9, 10},
		"phrygian": {0, 1, 3, 5, 7, 8, 10},
		"lydian":   {0, 2, 4, 6, 7, 9, 11},
		"mixo":     {0, 2, 4, 5, 7, 9, 10},
		"locrian":  {0, 1, 3, 5, 6, 8, 10},
	}
	if len(want) != len(parentMajorOffset) {
		t.Fatalf("%d scales tested, %d known", len(want), len(parentMajorOffset))
	}
	for scale, steps := range want {
		for _, tonic := range []int{0, 9} {
			set, ok := scalePitchClasses(tonic, scale)
			if !ok {
				t.Fatalf("%s unknown", scale)
			}
			var expect [12]bool
			for _, s := range steps {
				expect[(tonic+s)%12] = true
			}
			if set != expect {
				t.Errorf("%s on %d: %v, want %v", scale, tonic, set, expect)
			}
		}
	}
}

func TestInScaleShare(t *testing.T) {
	var c [12]float64
	c[9], c[0], c[6] = 1, 1, 2 // A and C in A minor, F# twice outside
	if got, ok := inScaleShare("A minor", c); !ok || got != 0.5 {
		t.Errorf("A minor: %v %v, want 0.5", got, ok)
	}
	if got, _ := inScaleShare("A dorian", c); got != 1 {
		t.Errorf("A dorian holds F#: %v, want 1", got)
	}
	if _, ok := inScaleShare("A minor", [12]float64{}); ok {
		t.Error("empty chroma gave a share")
	}
}

func hasCode(advice []Advice, code string) bool {
	return slicesIndex(codesOf(advice), code) >= 0
}

// TestKeyDifferentNeedsOutOfScaleEnergy: the riff on the agents page has A, C,
// E and G only, all in A minor, yet the profile ranks E minor first. The
// readings must not warn; scores that play outside A minor must.
func TestKeyDifferentNeedsOutOfScaleEnergy(t *testing.T) {
	a := analyze(t, inKeyScores["agents-riff"])
	k := a.Report.KeyReading
	if k == nil || k.Relation != "different" || !k.Agrees || k.InScaleShare < minInScaleShare {
		t.Fatalf("agents riff reading: %+v", k)
	}
	if hasCode(a.Report.Advice, "key_different") {
		t.Errorf("key_different on in-key notes: %+v", a.Report.Advice)
	}
	for name, source := range offKeyScores {
		a := analyze(t, source)
		k := a.Report.KeyReading
		if k == nil || k.Agrees || k.InScaleShare >= minInScaleShare {
			t.Errorf("%s: reading %+v, want it to disagree under %.2f", name, k, minInScaleShare)
			continue
		}
		var got *Advice
		for i := range a.Report.Advice {
			if a.Report.Advice[i].Code == "key_different" {
				got = &a.Report.Advice[i]
			}
		}
		wantSeverity, wantLimit := "warn", (1-warnInScaleShare)*100
		if k.InScaleShare >= warnInScaleShare {
			wantSeverity, wantLimit = "info", (1-minInScaleShare)*100
		}
		if got == nil || got.Severity != wantSeverity || got.Unit != "%" || got.Threshold == nil || got.Threshold.Kind != "max" ||
			math.Abs(got.Threshold.Value-wantLimit) > 1e-9 ||
			math.Abs(*got.Measured-(1-k.InScaleShare)*100) > 0.06 || !strings.Contains(got.Message, "falls outside the written key A minor") {
			t.Errorf("%s: advice %+v", name, got)
		}
	}
}

const flatTwoSections = `cicada 2
tempo 120
key c major
seed 1
instrument hold {
  voice poly {
    out = sine(pitch) * env(gate, 200ms) * velocity * 0.3
  }
}
track pad hold {}
pattern low { c3 c3 c3 c3 c3 c3 c3 c3 c3 c3 c3 c3 c3 c3 c3 c3 }
pattern high { e3 e3 e3 e3 e3 e3 e3 e3 e3 e3 e3 e3 e3 e3 e3 e3 }
scene a { pad = low }
scene b { pad = high }
song { a*8 b*8 }
`

func TestRangeFlatNeedsALongWindowAndTwoSections(t *testing.T) {
	long := analyze(t, flatTwoSections)
	l := long.Report.Loudness
	if long.Report.windowS < minRangeFlatSeconds || len(long.Report.Sections) < 2 || l == nil || l.LoudnessRangeLU == nil || *l.LoudnessRangeLU >= 3 {
		t.Fatalf("fixture: window %.1f s, %d sections, loudness %+v", long.Report.windowS, len(long.Report.Sections), l)
	}
	if !hasCode(long.Report.Advice, "range_flat") {
		t.Errorf("a long two-section flat score gives no range_flat: %v", codesOf(long.Report.Advice))
	}
	short := analyzeWith(t, flatTwoSections, Options{Bars: 2})
	if hasCode(short.Report.Advice, "range_flat") {
		t.Errorf("a 2-bar window (%.1f s) gave range_flat", short.Report.windowS)
	}
	// Report-level guards, each alone.
	r := everyAdviceReport(-3, "same")
	if !hasCode(buildAdvice(r, nil), "range_flat") {
		t.Fatal("the full report has no range_flat")
	}
	r.windowS = minRangeFlatSeconds - 1
	if hasCode(buildAdvice(r, nil), "range_flat") {
		t.Error("range_flat in a window under the minimum")
	}
	r = everyAdviceReport(-3, "same")
	r.Sections = r.Sections[:1]
	if hasCode(buildAdvice(r, nil), "range_flat") {
		t.Error("range_flat with one section")
	}
}

// TestKeyDifferentTiers: under warnInScaleShare the advice warns; from there
// to minInScaleShare it is info and says why it may be wrong.
func TestKeyDifferentTiers(t *testing.T) {
	for _, c := range []struct {
		share    float64
		severity string
		limit    float64
	}{{0.319, "warn", 50}, {0.499, "warn", 50}, {0.50, "info", 39}, {0.605, "info", 39}} {
		r := &Report{KeyReading: &KeyReading{Written: "A minor", Heard: "E minor", Relation: "different", InScaleShare: c.share}}
		got := buildAdvice(r, nil)
		if len(got) != 1 || got[0].Code != "key_different" || got[0].Severity != c.severity || got[0].Threshold.Value != c.limit {
			t.Fatalf("share %.3f: %+v", c.share, got)
		}
		if info := strings.Contains(got[0].Message, "risers and impacts can cause this"); info != (c.severity == "info") {
			t.Errorf("share %.3f: message %q", c.share, got[0].Message)
		}
	}
}
