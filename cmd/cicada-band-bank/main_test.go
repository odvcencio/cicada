package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/testwav"
)

func buildTestBank(t *testing.T) (string, BankIndex) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bandbank")
	index, err := BuildBank(dir, "", 48000)
	if err != nil {
		t.Fatal(err)
	}
	if index.Format != BankFormat || index.ABI != BankABI {
		t.Fatalf("bad bank header: %+v", index)
	}
	if len(index.Samples) == 0 {
		t.Fatal("bank lists no samples")
	}
	return dir, index
}

func goertzelPower(pcm []float32, rate int, freq float64, frames int) float64 {
	n := min(frames, len(pcm))
	var re, im float64
	for i := 0; i < n; i++ {
		phase := 2 * math.Pi * freq * float64(i) / float64(rate)
		x := float64(pcm[i])
		re += x * math.Cos(phase)
		im -= x * math.Sin(phase)
	}
	return re*re + im*im
}

func meanSquare(pcm []float32, from, to int) float64 {
	from = max(0, from)
	to = min(len(pcm), to)
	if to <= from {
		return 0
	}
	var sum float64
	for _, x := range pcm[from:to] {
		sum += float64(x) * float64(x)
	}
	return sum / float64(to-from)
}

func TestSyntheticBatteryVoicesAndTails(t *testing.T) {
	dir, index := buildTestBank(t)
	packDir := filepath.Join(dir, "packs", "band")
	if _, err := os.Stat(filepath.Join(packDir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	for _, s := range index.Samples {
		path := filepath.Join(dir, "bank", "samples", sampleBlobName(s.ID))
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("sample %s blob: %v", s.Name, err)
		}
		if info.Size() != blobBytes(s.Frames, s.Channels) {
			t.Fatalf("sample %s blob is %d bytes, index says %d", s.Name, info.Size(), blobBytes(s.Frames, s.Channels))
		}
	}
	pk, err := instrumentpack.Open(packDir, "manifest.json", "")
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := pk.Decode(48000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepared.New(48000); err != nil {
		t.Fatalf("band pack does not admit as an instrument: %v", err)
	}
	type voice struct {
		name string
		note uint8
		freq float64
	}
	voices := []voice{
		{"tenor1", 55, 197}, {"tenor2", 59, 249}, {"tenor3", 63, 314}, {"tenor4", 67, 392},
		{"bass1", 34, 59}, {"bass2", 38, 74}, {"bass3", 41, 88}, {"bass4", 45, 110}, {"bass5", 49, 139},
	}
	for i := 1; i < 4; i++ {
		if !(voices[i-1].freq < voices[i].freq) {
			t.Fatalf("tenor frequencies not ascending at %s", voices[i].name)
		}
	}
	for i := 5; i < len(voices); i++ {
		if !(voices[i-1].freq < voices[i].freq) {
			t.Fatalf("bass frequencies not ascending at %s", voices[i].name)
		}
	}
	// One primary attack take per voice, keyed by its note.
	byNote := map[uint8][]float32{}
	for _, z := range prepared.Zones {
		if z.Release || z.Position != 0 {
			continue
		}
		if _, ok := byNote[z.KeyLow]; !ok {
			byNote[z.KeyLow] = z.Region.Left
		}
	}
	candidates := make([]float64, len(voices))
	for i, v := range voices {
		candidates[i] = v.freq
	}
	for _, v := range voices {
		pcm, ok := byNote[v.note]
		if !ok {
			t.Fatalf("no primary attack take for %s (note %d)", v.name, v.note)
		}
		best := -1.0
		bestFreq := 0.0
		for _, f := range candidates {
			if p := goertzelPower(pcm, 48000, f, 8192); p > best {
				best, bestFreq = p, f
			}
		}
		if bestFreq != v.freq {
			t.Errorf("%s dominant mode is %g Hz, want its tuned %g Hz", v.name, bestFreq, v.freq)
		}
		tail := meanSquare(pcm, len(pcm)*4/5, len(pcm))
		if tail < 0.0001 {
			t.Errorf("%s tail died out: last fifth mean square %g", v.name, tail)
		}
	}
	// Tiered resident sets over the real pack zones keep shrinking.
	_, full := instrumentpack.SelectTierZones(prepared.Zones, instrumentpack.TierFull)
	_, live := instrumentpack.SelectTierZones(prepared.Zones, instrumentpack.TierLive)
	_, compact := instrumentpack.SelectTierZones(prepared.Zones, instrumentpack.TierCompact)
	if !(compact.PCMBytesAfter < live.PCMBytesAfter && live.PCMBytesAfter < full.PCMBytesAfter) {
		t.Errorf("pack tiers not compact < live < full: %d < %d < %d", compact.PCMBytesAfter, live.PCMBytesAfter, full.PCMBytesAfter)
	}
}

func TestBandChokeAndReleaseSurvive(t *testing.T) {
	dir, index := buildTestBank(t)
	manBytes, err := os.ReadFile(filepath.Join(dir, "packs", "band", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	man, err := instrumentpack.DecodeManifest(manBytes)
	if err != nil {
		t.Fatal(err)
	}
	var crashAttack, crashChoke, releaseFound bool
	for _, z := range man.Zones {
		if z.ChokeGroup == 1 && z.ChokeSustain && z.Gain > 0 && !z.Release {
			crashAttack = true
		}
		if z.Asset == "crash_choke1" && z.ChokeGroup == 1 && !z.ChokeSustain && z.Gain > 0 {
			crashChoke = true
		}
		if z.Release && z.Gain > 0 {
			releaseFound = true
		}
	}
	if !crashAttack {
		t.Error("crash choke-sustain attack zones missing from the pack")
	}
	if !crashChoke {
		t.Error("sounding crash hand-choke zone (non-zero gain, ChokeSustain false) missing")
	}
	if !releaseFound {
		t.Error("release zones missing from the pack")
	}
	byName := map[string]BankSample{}
	for _, s := range index.Samples {
		byName[s.Name] = s
	}
	if s, ok := byName["crash_choke1"]; !ok || !s.Protected || s.Priority != 100 || s.ChokeGroup != 1 {
		t.Errorf("crash_choke1 bank sample not protected: %+v (present=%v)", s, ok)
	}
	if s, ok := byName["crash_l1_r1"]; !ok || !s.ChokeSustain || s.ChokeGroup != 1 {
		t.Errorf("crash attack bank sample lost choke flags: %+v (present=%v)", s, ok)
	}
	rel, ok := byName["tenor1_rel1"]
	if !ok || !rel.Release || !rel.Protected {
		t.Errorf("tenor1 release bank sample not preserved: %+v (present=%v)", rel, ok)
	}
}

func TestProfileMeetsDeadline(t *testing.T) {
	dir, _ := buildTestBank(t)
	report, err := RunProfile(dir, 48000, 128, 0.25)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Ready {
		t.Error("verified bank not marked ready")
	}
	if report.P99BlockMS >= 2.0 {
		t.Errorf("p99 block %.3f ms, want under 2.0 ms", report.P99BlockMS)
	}
	if report.MissedDeadlines != 0 {
		t.Errorf("missed %d deadlines at 48 kHz/128 frames", report.MissedDeadlines)
	}
	if report.CallbackAllocs != 0 {
		t.Errorf("callback allocations = %d, want 0", report.CallbackAllocs)
	}
	if report.BankBytes == 0 || report.HeapBytes == 0 || report.Blocks == 0 {
		t.Errorf("profile sizes missing: %+v", report)
	}
}

func TestTruncatedBankIsRejected(t *testing.T) {
	dir, index := buildTestBank(t)
	blob := filepath.Join(dir, "bank", "samples", sampleBlobName(index.Samples[0].ID))
	info, err := os.Stat(blob)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(blob, info.Size()/2); err != nil {
		t.Fatal(err)
	}
	if _, err := RunProfile(dir, 48000, 128, 0.05); err == nil {
		t.Fatal("truncated bank blob was accepted for play")
	} else if !strings.Contains(err.Error(), "truncated") && !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("truncation refusal does not say why: %v", err)
	}
}

func TestSFZChokeOpcodes(t *testing.T) {
	wav := recording.EncodeWAV(make([]float32, 960), 48000)
	files := fstest.MapFS{
		"map.sfz": {Data: []byte(`<group> group=1
<region> sample=open.wav lokey=46 hikey=46
<region> sample=closed.wav lokey=42 hikey=42 group=1 off_by=1 off_mode=fast
<region> sample=crash.wav lokey=49 hikey=49 group=3 off_by=3 off_mode=normal
<group>
<region> sample=plain.wav lokey=36 hikey=36
`)},
		"open.wav":   {Data: wav},
		"closed.wav": {Data: wav},
		"crash.wav":  {Data: wav},
		"plain.wav":  {Data: wav},
	}
	p, err := recording.BuildSFZ(files, "map.sfz", "hats")
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[int]recording.Zone{}
	for _, z := range p.Manifest.Zones {
		byKey[z.KeyLow] = z
	}
	open := byKey[46]
	if open.ChokeGroup != 1 || !open.ChokeSustain {
		t.Errorf("open hat group=1 should be a choke-sustain member of 1, got %+v", open)
	}
	closed := byKey[42]
	if closed.ChokeGroup != 1 || closed.ChokeSustain {
		t.Errorf("closed hat off_by=1 should choke group 1 (ChokeSustain false), got %+v", closed)
	}
	crash := byKey[49]
	if crash.ChokeGroup != 3 || crash.ChokeSustain {
		t.Errorf("crash group=3 off_by=3 off_mode=normal should self-choke group 3, got %+v", crash)
	}
	if plain := byKey[36]; plain.ChokeGroup != 0 || plain.ChokeSustain {
		t.Errorf("plain region gained choke flags: %+v", plain)
	}
	dir := filepath.Join(t.TempDir(), "hats")
	if err := p.Write(dir); err != nil {
		t.Fatal(err)
	}
	prepared, err := instrumentpack.Load(dir, "manifest.json", p.Pin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepared.New(48000); err != nil {
		t.Fatalf("SFZ choke pack does not admit: %v", err)
	}
}

func TestKitReleaseAndChokeTakesSurvive(t *testing.T) {
	files := fstest.MapFS{
		"crash.wav":   {Data: testwav.Take(48000, testwav.Crash, .50, .52, .51)},
		"rel.wav":     {Data: testwav.Take(48000, testwav.ClosedHat, .35)},
		"choke.wav":   {Data: testwav.Take(48000, testwav.Snare, .50)},
		"recipe.json": {Data: []byte(`{"format":"cicada.kit-recipe/1","pieces":[{"name":"crash","note":49,"takes":["crash.wav"],"layers":1,"choke_note":50,"release_takes":["rel.wav"],"choke_takes":["choke.wav"]}]}`)},
	}
	recipe, err := recording.ParseKitRecipe(files["recipe.json"].Data)
	if err != nil {
		t.Fatal(err)
	}
	pack, report, err := recording.BuildKit("crashkit", recipe, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Pieces) != 1 || report.Pieces[0].ReleaseHits == 0 || report.Pieces[0].ChokeHits == 0 {
		t.Fatalf("optional takes not reported: %+v", report)
	}
	var release, choke, attack bool
	for _, z := range pack.Manifest.Zones {
		switch {
		case z.Release && z.Gain > 0 && z.Root == 49:
			release = true
		case z.Root == 50 && z.Gain > 0 && !z.ChokeSustain && z.ChokeGroup != 0:
			choke = true
		case z.Root == 49 && !z.Release && z.ChokeSustain && z.Gain > 0:
			attack = true
		}
	}
	if !attack {
		t.Error("crash attack zones lost ChokeSustain")
	}
	if !release {
		t.Error("release take did not survive as a non-zero-gain Release zone")
	}
	if !choke {
		t.Error("hand-choke take did not survive as a non-zero-gain choke zone on the choke note")
	}
	dir := filepath.Join(t.TempDir(), "crashkit")
	if err := pack.Write(dir); err != nil {
		t.Fatal(err)
	}
	prepared, err := instrumentpack.Load(dir, "manifest.json", pack.Pin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepared.New(48000); err != nil {
		t.Fatalf("kit pack with release/choke zones does not admit: %v", err)
	}
}

// testAttackPCM16 is a DC-offset attack take: 64 frames of +1000 (the DC
// offset alone), then 120 zero-mean +/- pairs riding on the same offset,
// decaying from 20000. Its global mean is exactly 1000, so DC removal
// leaves the pre-roll at exactly zero and the burst untouched.
func testAttackPCM16() []int16 {
	pcm := make([]int16, 0, 304)
	for i := 0; i < 64; i++ {
		pcm = append(pcm, 1000)
	}
	for i := 0; i < 120; i++ {
		amp := int16(20000 - i*100)
		pcm = append(pcm, 1000+amp, 1000-amp)
	}
	return pcm
}

func findAttackSample(t *testing.T, index BankIndex) BankSample {
	t.Helper()
	for _, s := range index.Samples {
		if s.Kind == "attack" {
			return s
		}
	}
	t.Fatal("bank index has no attack sample")
	return BankSample{}
}

func TestQuantizePCM16ToFloat32ExactBitsAndContentID(t *testing.T) {
	pcm16 := []int16{-32768, -16384, -1, 0, 1, 16384, 32767}
	got := QuantizePCM16ToFloat32(pcm16)
	if len(got) != len(pcm16) {
		t.Fatalf("quantized %d frames, want %d", len(got), len(pcm16))
	}
	for i, s := range pcm16 {
		want := float32(s) / 32768.0
		if math.Float32bits(got[i]) != math.Float32bits(want) {
			t.Errorf("frame %d: bits %08x, want %08x (float32(%d)/32768.0)", i, math.Float32bits(got[i]), math.Float32bits(want), s)
		}
	}
	// Explicit bit pins, independent of the formula used to compute want.
	if b := math.Float32bits(got[0]); b != 0xBF800000 {
		t.Errorf("-32768 bits %08x, want bf800000 (-1.0)", b)
	}
	if b := math.Float32bits(got[3]); b != 0 {
		t.Errorf("0 bits %08x, want 00000000", b)
	}
	if b := math.Float32bits(got[5]); b != 0x3F000000 {
		t.Errorf("16384 bits %08x, want 3f000000 (0.5)", b)
	}
	if len(QuantizePCM16ToFloat32(nil)) != 0 {
		t.Error("quantizing nil did not return empty")
	}

	// The staged attack's ID and SHA256 pin the same little-endian
	// float32 bytes QuantizePCM16ToFloat32 produced, under the
	// host/kernelimage Need.ID convention.
	trimmed := TrimAndRemoveDCAttack(QuantizePCM16ToFloat32(testAttackPCM16()), 48000, -60)
	if len(trimmed) != 240 {
		t.Fatalf("trimmed attack is %d frames, want the 240-frame burst", len(trimmed))
	}
	if trimmed[0] != float32(20000)/32768.0 {
		t.Fatalf("trimmed onset %v, want exact %v", trimmed[0], float32(20000)/32768.0)
	}
	blob := encodeBlob(trimmed, nil)
	sum := sha256.Sum256(blob)
	contentID := binary.LittleEndian.Uint64(sum[:8])
	if hex.EncodeToString(sum[:]) != sha256Hex(blob) {
		t.Fatal("sha256Hex disagrees with crypto/sha256 over the blob")
	}
	if contentID != SampleContentID(trimmed, nil) || contentID != kernelimage.AssetID(trimmed, nil) {
		t.Fatalf("content ID %016x, SampleContentID %016x, kernelimage.AssetID %016x", contentID, SampleContentID(trimmed, nil), kernelimage.AssetID(trimmed, nil))
	}
	meta, stagedBlob, err := StageAttackSample(AttackSampleInput{
		Name: "pin", Pack: "band", PCM16: testAttackPCM16(), SampleRate: 48000, Protected: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if meta.ID != contentID || meta.SHA256 != sha256Hex(blob) || meta.Frames != 240 || meta.Kind != "attack" {
		t.Fatalf("staged meta %+v, want ID %016x over %d frames", meta, contentID, len(trimmed))
	}
	if string(stagedBlob) != string(blob) {
		t.Fatal("staged blob differs from encodeBlob(trimmed PCM)")
	}
	for i := range trimmed {
		bits := binary.LittleEndian.Uint32(stagedBlob[i*4:])
		if bits != math.Float32bits(trimmed[i]) {
			t.Fatalf("blob frame %d bits %08x, want %08x", i, bits, math.Float32bits(trimmed[i]))
		}
	}
}

func TestTrimAndRemoveDCAttackZeroDCAndLatency(t *testing.T) {
	mono := make([]float32, 480)
	for i := 0; i < 240; i++ {
		mono[i] = 0.1 // DC offset only: silent pre-roll after DC removal
	}
	for k := 0; k < 120; k++ {
		a := float32(0.6 - float64(k)*0.004)
		mono[240+2*k] = 0.1 + a
		mono[240+2*k+1] = 0.1 - a
	}
	orig := append([]float32(nil), mono...)
	got := TrimAndRemoveDCAttack(mono, 48000, -40)
	for i := range mono {
		if mono[i] != orig[i] {
			t.Fatalf("input mutated at frame %d", i)
		}
	}
	// Latency invariant: dropped pre-roll (240) + trimmed length = input
	// length, and frame 0 of the result is the onset frame, transient
	// preserved (not trimmed away or faded).
	if len(got) != 240 {
		t.Fatalf("trimmed length %d, want 240 (480 - 240 pre-roll)", len(got))
	}
	if math.Abs(float64(got[0])-0.6) > 1e-6 {
		t.Fatalf("onset frame %v, want ~0.6 after DC removal", got[0])
	}
	var sum float64
	for _, x := range got {
		sum += float64(x)
	}
	if mean := sum / float64(len(got)); math.Abs(mean) > 1e-6 {
		t.Fatalf("trimmed mean (residual DC) %v, want ~0", mean)
	}
	// DC-only input collapses to one zero frame, never zero frames.
	dcOnly := TrimAndRemoveDCAttack([]float32{0.25, 0.25, 0.25, 0.25}, 48000, -60)
	if len(dcOnly) != 1 || dcOnly[0] != 0 {
		t.Fatalf("DC-only trim = %v, want exactly [0]", dcOnly)
	}
	if len(TrimAndRemoveDCAttack(nil, 48000, -60)) != 0 {
		t.Fatal("empty input did not trim to empty")
	}
}

func TestBankSampleLegacyJSONHasNoAttackFields(t *testing.T) {
	plain := BankSample{ID: 7, Name: "x", Pack: "band", Channels: 1, SampleRate: 48000, Frames: 4, SHA256: strings.Repeat("0", 64), Priority: 50}
	data, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"attack_phase", "correlation_rho", "take", "hand", "zone", "dynamic"} {
		if strings.Contains(string(data), field) {
			t.Errorf("legacy sample marshals %q: %s", field, data)
		}
	}
	var decoded BankSample
	legacy := `{"id":7,"name":"x","pack":"band","channels":1,"sample_rate":48000,"frames":4,"sha256":"` + strings.Repeat("0", 64) + `","priority":50}`
	if err := json.Unmarshal([]byte(legacy), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.AttackPhase != 0 || decoded.CorrelationRho != 0 || decoded.Take != 0 || decoded.Hand != "" || decoded.Zone != "" || decoded.Dynamic != "" {
		t.Fatalf("legacy JSON gained attack metadata: %+v", decoded)
	}
}

func addTestAttack(t *testing.T, dir string) BankSample {
	t.Helper()
	index, err := AddAttackSamples(dir, []AttackSampleInput{{
		Name: "snare_center_right_accent3", Pack: "band", PCM16: testAttackPCM16(), SampleRate: 48000,
		AttackPhase: 0.25, CorrelationRho: 0.92, Take: 3, Hand: "right", Zone: "center", Dynamic: "accent", Protected: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return findAttackSample(t, index)
}

func TestAttackSamplePreservedInBuiltBank(t *testing.T) {
	dir, _ := buildTestBank(t)
	attack := addTestAttack(t, dir)
	if attack.Kind != "attack" || attack.Priority != 100 || !attack.Protected {
		t.Fatalf("accented attack not classified protected/100: %+v", attack)
	}
	if attack.AttackPhase != 0.25 || attack.CorrelationRho != 0.92 || attack.Take != 3 || attack.Hand != "right" || attack.Zone != "center" || attack.Dynamic != "accent" {
		t.Fatalf("attack metadata not preserved in returned index: %+v", attack)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "bank", "bank.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"kind": "attack"`, `"attack_phase": 0.25`, `"correlation_rho": 0.92`, `"take": 3`, `"hand": "right"`, `"zone": "center"`, `"dynamic": "accent"`, `"priority": 100`, `"protected": true`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("bank.json missing %s", want)
		}
	}
	var onDisk BankIndex
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	if disk := findAttackSample(t, onDisk); disk != attack {
		t.Fatalf("attack sample on disk %+v, want %+v", disk, attack)
	}
	if _, err := AddAttackSamples(dir, []AttackSampleInput{{
		Name: "snare_center_right_accent3", Pack: "band", PCM16: testAttackPCM16(), SampleRate: 48000, Protected: true,
	}}); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("duplicate attack ID not refused as a conflict: %v", err)
	}
	verified, err := VerifyBank(dir)
	if err != nil {
		t.Fatalf("bank with staged attack does not verify: %v", err)
	}
	if findAttackSample(t, verified) != attack {
		t.Fatal("verified bank lost the attack sample")
	}
	report, err := RunProfile(dir, 48000, 128, 0.05)
	if err != nil {
		t.Fatalf("bank with staged attack does not profile: %v", err)
	}
	if !report.Ready {
		t.Error("bank with staged attack not marked ready")
	}
}

func TestAttackBankRejectsTruncatedAndMismatchedBlobs(t *testing.T) {
	dir, _ := buildTestBank(t)
	attack := addTestAttack(t, dir)
	blobPath := filepath.Join(dir, "bank", "samples", sampleBlobName(attack.ID))
	blob, err := os.ReadFile(blobPath)
	if err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(dir, "bank", "bank.json")
	indexJSON, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	restoreBlob := func() {
		t.Helper()
		if err := os.WriteFile(blobPath, blob, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mutateIndex := func(mutate func(*BankSample)) {
		t.Helper()
		var index BankIndex
		if err := json.Unmarshal(indexJSON, &index); err != nil {
			t.Fatal(err)
		}
		for i := range index.Samples {
			if index.Samples[i].Kind == "attack" {
				mutate(&index.Samples[i])
			}
		}
		data, err := json.MarshalIndent(index, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(indexPath, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Truncated blob: refused before play, by the verifier and the profiler.
	if err := os.Truncate(blobPath, int64(len(blob)/2)); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBank(dir); err == nil || (!strings.Contains(err.Error(), "truncated") && !strings.Contains(err.Error(), "bytes")) {
		t.Fatalf("truncated attack blob not refused with its reason: %v", err)
	}
	if _, err := RunProfile(dir, 48000, 128, 0.05); err == nil {
		t.Fatal("truncated attack bank was accepted for play")
	}
	restoreBlob()
	// Same-length corruption: SHA-256 mismatch.
	corrupt := append([]byte(nil), blob...)
	corrupt[0] ^= 0xff
	if err := os.WriteFile(blobPath, corrupt, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBank(dir); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("corrupt attack blob not refused as a mismatch: %v", err)
	}
	restoreBlob()
	// Index SHA-256 that no longer matches the intact blob.
	mutateIndex(func(s *BankSample) { s.SHA256 = strings.Repeat("0", 64) })
	if _, err := VerifyBank(dir); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("SHA-mismatched attack index not refused: %v", err)
	}
	if err := os.WriteFile(indexPath, indexJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	// Wrong rate on the attack entry.
	mutateIndex(func(s *BankSample) { s.SampleRate = 44100 })
	if _, err := VerifyBank(dir); err == nil || !strings.Contains(err.Error(), "rate") {
		t.Fatalf("wrong-rate attack sample not refused: %v", err)
	}
	if err := os.WriteFile(indexPath, indexJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	// ID reused from another sample: an ID conflict, before play.
	var index BankIndex
	if err := json.Unmarshal(indexJSON, &index); err != nil {
		t.Fatal(err)
	}
	otherID := index.Samples[0].ID
	mutateIndex(func(s *BankSample) { s.ID = otherID })
	if _, err := VerifyBank(dir); err == nil || (!strings.Contains(err.Error(), "conflict") && !strings.Contains(err.Error(), "twice")) {
		t.Fatalf("conflicting attack ID not refused: %v", err)
	}
	if err := os.WriteFile(indexPath, indexJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBank(dir); err != nil {
		t.Fatalf("restored attack bank does not verify: %v", err)
	}
}
