// cicada-band-bank builds a shared marching-band bank: instrument packs under
// packs/<name>/ plus a flat, hash-indexed sample bank under bank/. The same
// score pack format (cicada.instrument-pack/1) is used for every pack, and
// every bank sample blob is framed by its exact byte length and SHA-256 in
// bank/bank.json, so a truncated bank is refused before play.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	stdmath "math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/voice/sample"
)

// BankFormat is the bank/bank.json format tag.
const BankFormat = "cicada.band-bank/1"

// BankABI is the bank index ABI version written in the header.
const BankABI = 1

const defaultRate = 48000

// BankSample is one entry of the SHA-256 index in bank/bank.json. The blob
// for ID lives at bank/samples/<%016x id>.bin and holds interleaved
// little-endian float32 PCM: exactly Frames*Channels*4 bytes, whose SHA-256
// is SHA256. Priority is a host hint: 100 protected (release, choke-sustain,
// silent choke commands, accented attacks and sounding hand-chokes), 50 a
// primary round-robin take, 10 a secondary take.
//
// The attack metadata fields (AttackPhase and below) are optional and
// omitempty, so bank.json files written before attack staging existed stay
// byte-compatible: they simply omit the fields and decode with zero values.
// Attack samples staged with StageAttackSample carry Kind "attack"; their
// ID is the content ID (see SampleContentID), not a sequential index, and an
// accented/protected attack is classified Priority 100, Protected true.
type BankSample struct {
	ID             uint64  `json:"id"`
	Name           string  `json:"name"`
	Pack           string  `json:"pack"`
	Kind           string  `json:"kind,omitempty"`
	Note           int     `json:"note,omitempty"`
	Frequency      float64 `json:"frequency,omitempty"`
	Channels       int     `json:"channels"`
	SampleRate     int     `json:"sample_rate"`
	Frames         int     `json:"frames"`
	SHA256         string  `json:"sha256"`
	Priority       int     `json:"priority"`
	Protected      bool    `json:"protected,omitempty"`
	ChokeGroup     int     `json:"choke_group,omitempty"`
	ChokeSustain   bool    `json:"choke_sustain,omitempty"`
	Release        bool    `json:"release,omitempty"`
	BlobBytes      int64   `json:"blob_bytes,omitempty"`
	AttackPhase    float64 `json:"attack_phase,omitempty"`
	CorrelationRho float64 `json:"correlation_rho,omitempty"`
	Take           int     `json:"take,omitempty"`
	Hand           string  `json:"hand,omitempty"`
	Zone           string  `json:"zone,omitempty"`
	Dynamic        string  `json:"dynamic,omitempty"`
}

// BankIndex is the bank/bank.json document: ABI header plus the sample index.
type BankIndex struct {
	Format      string       `json:"format"`
	Magic       string       `json:"magic"`
	ABI         int          `json:"abi"`
	SampleRate  int          `json:"sample_rate"`
	SampleCount int          `json:"sample_count"`
	TotalBytes  int64        `json:"total_bytes"`
	Samples     []BankSample `json:"samples"`
}

// ProfileReport measures a verified bank under a render deadline.
type ProfileReport struct {
	Ready           bool    `json:"ready"`
	SampleRate      int     `json:"sample_rate"`
	BlockFrames     int     `json:"block_frames"`
	Blocks          int     `json:"blocks"`
	ColdLoadMS      float64 `json:"cold_load_ms"`
	BankBytes       int64   `json:"bank_bytes"`
	HeapBytes       uint64  `json:"heap_bytes"`
	VoiceSteals     int     `json:"voice_steals"`
	WorstBlockMS    float64 `json:"worst_block_ms"`
	P99BlockMS      float64 `json:"p99_block_ms"`
	MissedDeadlines int     `json:"missed_deadlines"`
	CallbackAllocs  int64   `json:"callback_allocs"`
}

func sampleBlobName(id uint64) string { return fmt.Sprintf("%016x.bin", id) }
func sampleKey(id uint64) string      { return fmt.Sprintf("%016x", id) }

func blobBytes(frames, channels int) int64 { return int64(frames) * int64(channels) * 4 }

func encodeBlob(left, right []float32) []byte {
	channels := 1
	if len(right) > 0 {
		channels = 2
	}
	out := make([]byte, 0, len(left)*channels*4)
	var buf [4]byte
	for i := range left {
		binary.LittleEndian.PutUint32(buf[:], stdmath.Float32bits(left[i]))
		out = append(out, buf[:]...)
		if channels == 2 {
			binary.LittleEndian.PutUint32(buf[:], stdmath.Float32bits(right[i]))
			out = append(out, buf[:]...)
		}
	}
	return out
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// --- deterministic attack-contact staging ---------------------------------
//
// Attack takes arrive as 16-bit PCM. They are quantized to float32 exactly
// once, here, so the resident float32 a pack decodes later is a pure
// function of the source int16 values, and every ID/hash below is computed
// over those same float32 values as little-endian IEEE-754 bytes.

// QuantizePCM16ToFloat32 converts int16 PCM to float32 by the exact,
// immutable rule float32(s) / 32768.0: -32768 maps to -1.0 and 32767 to
// 32767/32768. Division by a power of two is exact in binary floating
// point, so the mapping is bit-identical on every architecture and the
// result feeds BankSample.ID/SHA256 computation without further rounding.
func QuantizePCM16ToFloat32(pcm []int16) []float32 {
	out := make([]float32, len(pcm))
	for i, s := range pcm {
		out[i] = float32(s) / 32768.0
	}
	return out
}

// TrimAndRemoveDCAttack returns a copy of mono with its DC offset removed
// and its leading silent pre-roll trimmed. The DC offset is the arithmetic
// mean of all frames, accumulated sequentially in float64 (deterministic
// order, no pairwise or architecture-dependent summation), subtracted from
// every frame. Frames before the first frame whose DC-removed magnitude
// reaches 10^(thresholdDB/20) (computed with detmath.Exp, never the
// architecture-dependent math.Pow, so the threshold is identical on
// amd64, arm64 and WebAssembly) are
// dropped; trimming starts exactly at that first crossing frame, so the
// onset transient itself is preserved and the trimmed length plus the
// dropped pre-roll always equals the input length. A finite run keeps at
// least one frame: an all-silent or DC-only take collapses to a single
// zero frame instead of vanishing. Empty input returns empty output.
// sampleRate is part of the staging contract (attack takes are staged at a
// known rate) but the threshold is an amplitude in dBFS, so the rate does
// not change the result. The input slice is never mutated.
func TrimAndRemoveDCAttack(mono []float32, sampleRate int, thresholdDB float64) []float32 {
	if len(mono) == 0 {
		return []float32{}
	}
	var sum float64
	for _, x := range mono {
		sum += float64(x)
	}
	mean := sum / float64(len(mono))
	clean := make([]float32, len(mono))
	for i, x := range mono {
		clean[i] = float32(float64(x) - mean)
	}
	var threshold float64
	switch {
	case stdmath.IsNaN(thresholdDB):
		threshold = 0 // no trim: every frame reaches a zero threshold
	case stdmath.IsInf(thresholdDB, 1):
		threshold = stdmath.Inf(1)
	case stdmath.IsInf(thresholdDB, -1):
		threshold = 0
	default:
		threshold = detmath.Exp(thresholdDB * (stdmath.Ln10 / 20))
	}
	onset := len(clean)
	for i, x := range clean {
		if stdmath.Abs(float64(x)) >= threshold {
			onset = i
			break
		}
	}
	if onset >= len(clean) {
		return clean[len(clean)-1:]
	}
	return clean[onset:]
}

// SampleContentID is the Need.ID convention of host/kernelimage: the first
// eight bytes, little endian, of the SHA-256 of the float32 PCM, channel
// after channel (left then right, planar), each sample as little-endian
// IEEE-754 float32. For mono PCM the planar and interleaved byte orders
// coincide, so a mono attack's ID is also the first eight bytes of its
// bank blob SHA-256.
func SampleContentID(left, right []float32) uint64 {
	h := sha256.New()
	var b [4]byte
	for _, pcm := range [][]float32{left, right} {
		for _, x := range pcm {
			binary.LittleEndian.PutUint32(b[:], stdmath.Float32bits(x))
			h.Write(b[:])
		}
	}
	var sum [sha256.Size]byte
	return binary.LittleEndian.Uint64(h.Sum(sum[:0]))
}

// AttackSampleInput is one deterministic attack-contact take to stage.
// PCM16 is the raw source; ThresholdDB of 0 selects the staging default of
// -60 dBFS (pass TrimAndRemoveDCAttack directly for a literal 0 dB trim).
// Protected marks an accented/protected attack: it is classified
// Priority 100, Protected true; an unprotected attack is a primary take
// (Priority 50). SampleRate 0 selects the bank rate in AddAttackSamples
// and defaultRate in StageAttackSample.
type AttackSampleInput struct {
	Name           string
	Pack           string
	PCM16          []int16
	SampleRate     int
	ThresholdDB    float64
	AttackPhase    float64
	CorrelationRho float64
	Take           int
	Hand           string
	Zone           string
	Dynamic        string
	Protected      bool
	ChokeGroup     int
	ChokeSustain   bool
	Release        bool
}

// StageAttackSample quantizes one PCM16 attack take to float32, removes DC
// and trims silent pre-roll, and returns its bank metadata plus the exact
// blob bytes to store. The metadata has Kind "attack", Channels 1,
// SHA256 over the little-endian float32 blob, and ID = SampleContentID of
// the staged mono PCM, so ID and SHA256 pin the same source bytes. It
// refuses empty or non-finite takes, out-of-range correlation, and a
// (cryptographically negligible) zero content ID before anything is
// written to a bank.
func StageAttackSample(in AttackSampleInput) (BankSample, []byte, error) {
	var meta BankSample
	if len(in.PCM16) == 0 {
		return meta, nil, fmt.Errorf("attack sample %q has no PCM16 frames", in.Name)
	}
	rate := in.SampleRate
	if rate == 0 {
		rate = defaultRate
	}
	if rate < 8000 || rate > 192000 {
		return meta, nil, fmt.Errorf("attack sample %q sample rate %d is outside 8000 to 192000", in.Name, rate)
	}
	if in.Take < 0 {
		return meta, nil, fmt.Errorf("attack sample %q take %d is negative", in.Name, in.Take)
	}
	if stdmath.IsNaN(in.AttackPhase) || stdmath.IsInf(in.AttackPhase, 0) {
		return meta, nil, fmt.Errorf("attack sample %q attack_phase is not finite", in.Name)
	}
	if stdmath.IsNaN(in.CorrelationRho) || stdmath.IsInf(in.CorrelationRho, 0) || in.CorrelationRho < -1 || in.CorrelationRho > 1 {
		return meta, nil, fmt.Errorf("attack sample %q correlation_rho %v is outside [-1, 1]", in.Name, in.CorrelationRho)
	}
	thresholdDB := in.ThresholdDB
	if thresholdDB == 0 {
		thresholdDB = -60
	}
	pcm := TrimAndRemoveDCAttack(QuantizePCM16ToFloat32(in.PCM16), rate, thresholdDB)
	if len(pcm) == 0 {
		return meta, nil, fmt.Errorf("attack sample %q is empty after DC removal and trim", in.Name)
	}
	id := SampleContentID(pcm, nil)
	if id == 0 {
		return meta, nil, fmt.Errorf("attack sample %q content ID is zero", in.Name)
	}
	blob := encodeBlob(pcm, nil)
	name := in.Name
	if name == "" {
		parts := []string{}
		for _, p := range []string{in.Zone, in.Hand, in.Dynamic} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if in.Take > 0 {
			parts = append(parts, fmt.Sprintf("take%d", in.Take))
		}
		name = strings.Join(parts, "_")
	}
	if name == "" {
		return meta, nil, fmt.Errorf("attack sample name is required (or zone/hand/dynamic to derive one)")
	}
	pack := in.Pack
	if pack == "" {
		pack = "attack"
	}
	priority := 50
	if in.Protected {
		priority = 100
	}
	meta = BankSample{
		ID: id, Name: name, Pack: pack, Kind: "attack",
		Channels: 1, SampleRate: rate, Frames: len(pcm),
		SHA256: sha256Hex(blob), Priority: priority, Protected: in.Protected,
		ChokeGroup: in.ChokeGroup, ChokeSustain: in.ChokeSustain, Release: in.Release,
		BlobBytes:   int64(len(blob)),
		AttackPhase: in.AttackPhase, CorrelationRho: in.CorrelationRho,
		Take: in.Take, Hand: in.Hand, Zone: in.Zone, Dynamic: in.Dynamic,
	}
	return meta, blob, nil
}

// AddAttackSamples stages PCM16 attack takes into an existing verified
// bank: it refuses an unready bank, a wrong-rate take, or an ID conflict
// with an existing (or batch) sample before writing anything, then writes
// each blob and republishes bank.json with updated counts. Existing
// samples and packs are untouched, so one call is one revision of the
// index. A take whose SampleRate is 0 stages at the bank's rate.
func AddAttackSamples(bankDir string, inputs []AttackSampleInput) (BankIndex, error) {
	var index BankIndex
	if len(inputs) == 0 {
		return index, fmt.Errorf("no attack samples to add to bank %s", bankDir)
	}
	index, err := readBankIndex(bankDir)
	if err != nil {
		return index, err
	}
	if _, err := verifyBankBlobs(bankDir, index); err != nil {
		return index, fmt.Errorf("bank is not ready: %w", err)
	}
	byID := map[uint64]string{}
	for _, s := range index.Samples {
		byID[s.ID] = s.Name
	}
	type staged struct {
		meta BankSample
		blob []byte
	}
	var pending []staged
	for _, in := range inputs {
		if in.SampleRate == 0 {
			in.SampleRate = index.SampleRate
		}
		meta, blob, err := StageAttackSample(in)
		if err != nil {
			return index, err
		}
		if meta.SampleRate != index.SampleRate {
			return index, fmt.Errorf("attack sample %s (%s) sample rate %d, bank is %d (wrong rate)", sampleKey(meta.ID), meta.Name, meta.SampleRate, index.SampleRate)
		}
		if prev, dup := byID[meta.ID]; dup {
			return index, fmt.Errorf("attack sample %s (%s) ID conflict with existing bank sample %q", sampleKey(meta.ID), meta.Name, prev)
		}
		byID[meta.ID] = meta.Name
		if _, err := os.Stat(filepath.Join(bankDir, "bank", "samples", sampleBlobName(meta.ID))); err == nil {
			return index, fmt.Errorf("attack sample %s (%s) ID conflict: blob already exists", sampleKey(meta.ID), meta.Name)
		} else if !os.IsNotExist(err) {
			return index, err
		}
		pending = append(pending, staged{meta: meta, blob: blob})
	}
	samplesDir := filepath.Join(bankDir, "bank", "samples")
	if err := os.MkdirAll(samplesDir, 0o755); err != nil {
		return index, err
	}
	for _, p := range pending {
		if err := os.WriteFile(filepath.Join(samplesDir, sampleBlobName(p.meta.ID)), p.blob, 0o644); err != nil {
			return index, err
		}
		index.Samples = append(index.Samples, p.meta)
		index.TotalBytes += p.meta.BlobBytes
	}
	index.SampleCount = len(index.Samples)
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return index, err
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(bankDir, "bank", "bank.json"), data, 0o644); err != nil {
		return index, err
	}
	return index, nil
}

// priorityOf ranks a sample from the zones that play its asset.
func priorityOf(zones []instrumentpack.Zone) (priority int, protected bool, chokeGroup int, chokeSustain, release bool) {
	priority = 10
	for _, z := range zones {
		if z.ChokeGroup != 0 && chokeGroup == 0 {
			chokeGroup = z.ChokeGroup
		}
		if z.ChokeSustain {
			chokeSustain = true
		}
		if z.Release {
			release = true
		}
		if z.Release || z.ChokeSustain || z.Layer >= 96 || z.VelocityLow >= 96 || (z.ChokeGroup != 0 && z.Gain == 0) {
			protected = true
		}
		if z.Position == 0 && priority < 50 {
			priority = 50
		}
	}
	if protected {
		priority = 100
	}
	return priority, protected, chokeGroup, chokeSustain, release
}

type pendingSample struct {
	meta BankSample // ID assigned at write time
	blob []byte
}

// BuildBank writes a band bank to outDir. When sourceDir is empty it builds
// the built-in deterministic synthetic battery (4 tenors, 5 basses, marching
// snare and crash cymbals with a hand-choke take). When sourceDir holds packs
// (subdirectories with manifest.json, or one pack directory itself) they are
// verified, copied to packs/<name>/, and indexed into the bank. outDir must
// not already hold a bank.
func BuildBank(outDir, sourceDir string, sampleRate int) (BankIndex, error) {
	var index BankIndex
	if outDir == "" {
		return index, fmt.Errorf("an output bank directory is required")
	}
	if sampleRate == 0 {
		sampleRate = defaultRate
	}
	if sampleRate < 8000 || sampleRate > 192000 {
		return index, fmt.Errorf("sample rate %d is outside 8000 to 192000", sampleRate)
	}
	if entries, err := os.ReadDir(outDir); err == nil && len(entries) > 0 {
		return index, fmt.Errorf("output directory %s already holds a bank; choose an empty one", outDir)
	} else if err != nil && !os.IsNotExist(err) {
		return index, err
	}
	var pending []pendingSample
	if strings.TrimSpace(sourceDir) == "" {
		pack, err := buildSyntheticPack(sampleRate)
		if err != nil {
			return index, err
		}
		pending = pack.pending
		if err := writeSyntheticPack(outDir, pack); err != nil {
			return index, err
		}
	} else {
		_, packPending, headRate, err := sourceBank(outDir, sourceDir)
		if err != nil {
			return index, err
		}
		pending = packPending
		sampleRate = headRateOr(sampleRate, headRate)
	}
	// Assign IDs in pending order and write blobs.
	bankSamplesDir := filepath.Join(outDir, "bank", "samples")
	if err := os.MkdirAll(bankSamplesDir, 0o755); err != nil {
		return index, err
	}
	index = BankIndex{Format: BankFormat, Magic: "CICB", ABI: BankABI, SampleRate: sampleRate}
	var total int64
	for i := range pending {
		pending[i].meta.ID = uint64(i + 1)
		pending[i].meta.BlobBytes = int64(len(pending[i].blob))
		if want := blobBytes(pending[i].meta.Frames, pending[i].meta.Channels); pending[i].meta.BlobBytes != want {
			return index, fmt.Errorf("bank sample %s has %d blob bytes, want %d", pending[i].meta.Name, pending[i].meta.BlobBytes, want)
		}
		pending[i].meta.SHA256 = sha256Hex(pending[i].blob)
		name := sampleBlobName(pending[i].meta.ID)
		if err := os.WriteFile(filepath.Join(bankSamplesDir, name), pending[i].blob, 0o644); err != nil {
			return index, err
		}
		total += pending[i].meta.BlobBytes
		index.Samples = append(index.Samples, pending[i].meta)
	}
	index.SampleCount = len(index.Samples)
	index.TotalBytes = total
	if index.SampleRate == 0 && len(index.Samples) > 0 {
		index.SampleRate = index.Samples[0].SampleRate
	}
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return index, err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Join(outDir, "bank"), 0o755); err != nil {
		return index, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "bank", "bank.json"), data, 0o644); err != nil {
		return index, err
	}
	return index, nil
}

func headRateOr(arg, head int) int {
	if head > 0 && arg == defaultRate {
		return head
	}
	return arg
}

// writeSyntheticPack writes a built synthetic pack under packs/<id>/.
func writeSyntheticPack(outDir string, pack synthPack) error {
	dir := filepath.Join(outDir, "packs", pack.manifest.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, data := range pack.files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

type synthPack struct {
	manifest instrumentpack.Manifest
	files    map[string][]byte
	pending  []pendingSample
}

// --- deterministic synthetic battery -------------------------------------

type voiceSpec struct {
	name         string
	kind         string
	note         int
	freq         float64
	tau          float64
	duration     float64
	chokeGroup   int
	chokeSustain bool
}

func batteryVoices() []voiceSpec {
	return []voiceSpec{
		{"tenor1", "tenor", 55, 197, 0.13, 0.32, 0, false},
		{"tenor2", "tenor", 59, 249, 0.12, 0.32, 0, false},
		{"tenor3", "tenor", 63, 314, 0.11, 0.30, 0, false},
		{"tenor4", "tenor", 67, 392, 0.10, 0.30, 0, false},
		{"bass1", "bass", 34, 59, 0.28, 0.48, 0, false},
		{"bass2", "bass", 38, 74, 0.26, 0.48, 0, false},
		{"bass3", "bass", 41, 88, 0.24, 0.46, 0, false},
		{"bass4", "bass", 45, 110, 0.22, 0.44, 0, false},
		{"bass5", "bass", 49, 139, 0.20, 0.42, 0, false},
		{"snare", "snare", 36, 185, 0.09, 0.26, 0, false},
		{"crash", "crash", 81, 5233, 0.38, 0.55, 1, true},
	}
}

const crashChokeNote = 82

// lcg is a deterministic noise source (no architecture-dependent calls).
type lcg struct{ state uint64 }

func (l *lcg) next() float64 {
	l.state = l.state*6364136223846793005 + 1442695040888963407
	return float64(int64(l.state>>11))/float64(uint64(1)<<53)*2 - 1
}

// synthVoice renders one take. Deterministic in (spec, take, rate, release):
// modal decay with detmath oscillators, a short noise attack, and a longer
// ringing tail for pitched drums. Release variants are hand-muted: shorter
// and noisier, keeping the voice's fundamental.
func synthVoice(v voiceSpec, take int, rate int, release bool) []float32 {
	frames := int(v.duration * float64(rate))
	tau := v.tau
	if release {
		frames = int(v.duration * 0.4 * float64(rate))
		tau *= 0.22
	}
	seed := uint64(0x9e3779b97f4a7c15) ^ uint64(take*7919+13) ^ uint64(v.note<<7) ^ uint64(int(v.freq))
	if release {
		seed ^= 0x51ab
	}
	rng := &lcg{state: seed}
	detuneCents := float64((take*37+11)%17 - 8)
	freqScale := detmath.Exp2(detuneCents / 1200)
	type mode struct{ ratio, amp, tauScale float64 }
	var modes []mode
	switch v.kind {
	case "tenor":
		modes = []mode{{1, 1, 1}, {2.02, 0.34, 0.55}, {2.94, 0.17, 0.3}, {4.18, 0.09, 0.18}}
	case "bass":
		modes = []mode{{1, 1, 1}, {2.0, 0.4, 0.6}, {3.0, 0.18, 0.35}, {4.05, 0.08, 0.2}}
	case "snare":
		modes = []mode{{1, 0.5, 1}, {1.84, 0.26, 0.7}, {2.9, 0.12, 0.4}}
	case "crash":
		modes = []mode{{1, 0.5, 1}, {1.47, 0.34, 0.8}, {2.09, 0.22, 0.6}, {2.9, 0.12, 0.4}}
	}
	pcm := make([]float32, frames)
	noisePrev := 0.0
	peak := 0.0
	for i := 0; i < frames; i++ {
		t := float64(i) / float64(rate)
		var s float64
		for _, m := range modes {
			s += m.amp * detmath.Exp(-t/(tau*m.tauScale)) * detmath.SinPi(2*m.ratio*v.freq*freqScale*t)
		}
		noise := rng.next()
		attack := detmath.Exp(-t / 0.006)
		var body float64
		switch v.kind {
		case "snare":
			body = 0.85*detmath.Exp(-t/0.07)*noise + 0.35*attack*noise
		case "crash":
			high := noise - noisePrev
			body = 0.5*detmath.Exp(-t/0.3)*noise + 0.6*attack*high
		default:
			body = 0.28*attack*noise + 0.10*detmath.Exp(-t/0.03)*noise
			if release {
				// Hand scrape over the muted head.
				lp := 0.6*noisePrev + 0.4*noise
				body += 0.3 * detmath.Exp(-t/0.05) * lp
			}
		}
		noisePrev = noise
		s += body
		if s > peak {
			peak = s
		} else if -s > peak {
			peak = -s
		}
		pcm[i] = float32(s)
	}
	if peak <= 0 {
		peak = 1
	}
	target := 0.82
	if release {
		target = 0.6
	}
	// Small deterministic per-take level variation.
	target *= 0.9 + 0.05*float64(take%3)
	scale := target / peak
	for i := range pcm {
		pcm[i] = float32(float64(pcm[i]) * scale)
	}
	return pcm
}

// synthChokeTake renders the sounding crash hand-choke/scrape take.
func synthChokeTake(rate int) []float32 {
	frames := int(0.18 * float64(rate))
	rng := &lcg{state: 0xc0ffee1234567}
	pcm := make([]float32, frames)
	prev := 0.0
	peak := 0.0
	for i := 0; i < frames; i++ {
		t := float64(i) / float64(rate)
		noise := rng.next()
		high := noise - prev
		prev = noise
		s := detmath.Exp(-t/0.055) * (0.7*high + 0.3*noise)
		s += 0.15 * detmath.Exp(-t/0.02) * detmath.SinPi(2*4200*t)
		if s > peak {
			peak = s
		} else if -s > peak {
			peak = -s
		}
		pcm[i] = float32(s)
	}
	if peak <= 0 {
		peak = 1
	}
	scale := 0.55 / peak
	for i := range pcm {
		pcm[i] = float32(float64(pcm[i]) * scale)
	}
	return pcm
}

func gzipWAV(pcm []float32, rate int) (gz []byte, wav []byte) {
	wav = recording.EncodeWAV(pcm, rate)
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(wav)
	_ = w.Close()
	return buf.Bytes(), wav
}

func buildSyntheticPack(rate int) (synthPack, error) {
	voices := batteryVoices()
	pack := synthPack{files: map[string][]byte{}}
	man := &pack.manifest
	man.Format = instrumentpack.Format
	man.ID = "band"
	man.Description = "Built-in synthetic marching battery: 4 tenors, 5 basses, snare and crash"
	man.Config.Voices = 16
	man.Config.Gain = 1
	man.Config.Amp = sample.Envelope{Attack: 2, Sustain: 1, Release: 80}
	man.Config.Filter.Sustain = 1
	meta := map[string]voiceSpec{}
	pcmByAsset := map[string][]float32{}
	addAsset := func(id string, pcm []float32, v voiceSpec, kind string, note int, freq float64) {
		pcmByAsset[id] = pcm
		gz, wav := gzipWAV(pcm, rate)
		asset := instrumentpack.Asset{
			ID: id, Path: id + ".wav.gz", SHA256: recording.Digest(gz), Bytes: int64(len(gz)),
			WAVSHA256: recording.Digest(wav), WAVBytes: int64(len(wav)),
			Frames: len(pcm), Rate: rate, Channels: 1,
			SourceURL: "https://cicada.invalid/band-bank/synthetic-battery", SourceSHA256: recording.Digest(wav),
			License: "CC0-1.0", LicenseURL: "https://cicada.invalid/licenses/cc0-1.0",
		}
		man.Assets = append(man.Assets, asset)
		pack.files[asset.Path] = gz
		meta[id] = voiceSpec{name: v.name, kind: kind, note: note, freq: freq}
	}
	voiceIndex := map[string]int{}
	for i, v := range voices {
		voiceIndex[v.name] = i + 1
		// Four velocity layers' worth of takes: two velocity layers, four
		// round robins each, so tier reduction has secondary takes to shed.
		for layer := 0; layer < 2; layer++ {
			vlow, vhigh := 1+layer*127/2, (layer+1)*127/2
			gain := 0.65
			if layer == 1 {
				gain = 1.0
			}
			for rr := 0; rr < 4; rr++ {
				take := layer*4 + rr
				id := fmt.Sprintf("%s_l%d_r%d", v.name, layer+1, rr+1)
				addAsset(id, synthVoice(v, take, rate, false), v, v.kind, v.note, v.freq)
				man.Zones = append(man.Zones, instrumentpack.Zone{
					ChokeGroup: v.chokeGroup, ChokeSustain: v.chokeSustain, OneShot: true,
					Asset: id, Root: v.note, KeyLow: v.note, KeyHigh: v.note,
					VelocityLow: vlow, VelocityHigh: vhigh, Layer: (vlow + vhigh) / 2,
					Group: i + 1, Position: rr, Count: 4,
					Gain: gain,
				})
			}
		}
		// Hand-mute release take for every pitched voice and the snare.
		if v.kind != "crash" {
			id := v.name + "_rel1"
			addAsset(id, synthVoice(v, 91, rate, true), v, v.kind, v.note, v.freq)
			man.Zones = append(man.Zones, instrumentpack.Zone{
				ChokeGroup: v.chokeGroup, ChokeSustain: v.chokeSustain, OneShot: true, Release: true,
				Asset: id, Root: v.note, KeyLow: v.note, KeyHigh: v.note,
				VelocityLow: 1, VelocityHigh: 127, Layer: 64,
				Group: i + 1, Position: 0, Count: 1, Gain: 0.8,
			})
		}
	}
	// Sounding crash hand-choke on its own note, in the crash choke group as
	// a non-sustain zone, so triggering it damps ringing crash hits.
	crash := voices[len(voices)-1]
	{
		id := "crash_choke1"
		addAsset(id, synthChokeTake(rate), crash, "choke", crashChokeNote, 0)
		man.Zones = append(man.Zones, instrumentpack.Zone{
			ChokeGroup: 1, ChokeSustain: false, OneShot: true,
			Asset: id, Root: crashChokeNote, KeyLow: crashChokeNote, KeyHigh: crashChokeNote,
			VelocityLow: 1, VelocityHigh: 127, Layer: 64,
			Group: 200, Position: 0, Count: 1, Gain: 0.5,
		})
	}
	manifestBytes, err := json.MarshalIndent(*man, "", "  ")
	if err != nil {
		return pack, err
	}
	manifestBytes = append(manifestBytes, '\n')
	if _, err := instrumentpack.DecodeManifest(manifestBytes); err != nil {
		return pack, fmt.Errorf("synthetic band pack does not validate: %w", err)
	}
	pack.files["manifest.json"] = manifestBytes
	// Pending bank samples, one per asset, in manifest order.
	zonesByAsset := map[string][]instrumentpack.Zone{}
	for _, z := range man.Zones {
		zonesByAsset[z.Asset] = append(zonesByAsset[z.Asset], z)
	}
	for _, a := range man.Assets {
		pcm := pcmByAsset[a.ID]
		zones := zonesByAsset[a.ID]
		priority, protected, chokeGroup, chokeSustain, release := priorityOf(zones)
		// A sounding hand-choke zone is protected: losing it loses the
		// choke gesture itself. It is the only non-sustain choke-group
		// attack with non-zero gain in this pack.
		if meta[a.ID].kind == "choke" {
			priority, protected = 100, true
		}
		v := meta[a.ID]
		pending := pendingSample{
			meta: BankSample{
				Name: a.ID, Pack: man.ID, Kind: v.kind, Note: v.note, Frequency: v.freq,
				Channels: 1, SampleRate: rate, Frames: len(pcm),
				Priority: priority, Protected: protected,
				ChokeGroup: chokeGroup, ChokeSustain: chokeSustain, Release: release,
			},
			blob: encodeBlob(pcm, nil),
		}
		pack.pending = append(pack.pending, pending)
	}
	return pack, nil
}

func syntheticBankUnused(rate int) ([]pendingSample, error) {
	pack, err := buildSyntheticPack(rate)
	if err != nil {
		return nil, err
	}
	return pack.pending, nil
}

// --- source pack derivation ----------------------------------------------

func sourceBank(outDir, sourceDir string) (copied int, pending []pendingSample, headRate int, err error) {
	info, err := os.Stat(sourceDir)
	if err != nil || !info.IsDir() {
		return 0, nil, 0, fmt.Errorf("source %s is not a pack directory", sourceDir)
	}
	var packDirs []string
	if _, err := os.Stat(filepath.Join(sourceDir, "manifest.json")); err == nil {
		packDirs = append(packDirs, sourceDir)
	} else {
		entries, err := os.ReadDir(sourceDir)
		if err != nil {
			return 0, nil, 0, err
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(sourceDir, e.Name())
			if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err == nil {
				packDirs = append(packDirs, dir)
			}
		}
	}
	sort.Strings(packDirs)
	if len(packDirs) == 0 {
		return 0, nil, 0, fmt.Errorf("no instrument packs (manifest.json) found under %s", sourceDir)
	}
	for _, packDir := range packDirs {
		pk, err := instrumentpack.Open(packDir, "manifest.json", "")
		if err != nil {
			return 0, nil, 0, fmt.Errorf("source pack %s: %w", packDir, err)
		}
		man := pk.Manifest()
		// Copy regular files verbatim into packs/<manifest id>/.
		dest := filepath.Join(outDir, "packs", man.ID)
		walkErr := filepath.WalkDir(packDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(packDir, path)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("source pack file %s escapes the pack", path)
			}
			if d.IsDir() {
				return os.MkdirAll(filepath.Join(dest, rel), 0o755)
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("source pack file %s is not a regular file", path)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dest, rel)), 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dest, rel), data, 0o644)
		})
		if walkErr != nil {
			return 0, nil, 0, walkErr
		}
		copied++
		zonesByAsset := map[string][]instrumentpack.Zone{}
		for _, z := range man.Zones {
			zonesByAsset[z.Asset] = append(zonesByAsset[z.Asset], z)
		}
		for _, a := range man.Assets {
			raw, err := os.ReadFile(filepath.Join(packDir, filepath.FromSlash(a.Path)))
			if err != nil {
				return 0, nil, 0, fmt.Errorf("source pack %s asset %s: %w", man.ID, a.ID, err)
			}
			region, err := instrumentpack.DecodeAsset(a, raw)
			if err != nil {
				return 0, nil, 0, fmt.Errorf("source pack %s asset %s: %w", man.ID, a.ID, err)
			}
			zones := zonesByAsset[a.ID]
			priority, protected, chokeGroup, chokeSustain, release := priorityOf(zones)
			note := 0
			if len(zones) > 0 {
				note = zones[0].Root
			}
			// A non-sustain choke-group attack that sounds is how a
			// hand-choke take survives derivation: protect it.
			for _, z := range zones {
				if z.ChokeGroup != 0 && !z.ChokeSustain && z.Gain > 0 {
					protected, priority = true, 100
				}
			}
			channels := 1
			if len(region.Right) > 0 {
				channels = 2
			}
			if headRate == 0 {
				headRate = a.Rate
			}
			pending = append(pending, pendingSample{
				meta: BankSample{
					Name: a.ID, Pack: man.ID, Kind: "sample", Note: note,
					Channels: channels, SampleRate: a.Rate, Frames: len(region.Left),
					Priority: priority, Protected: protected,
					ChokeGroup: chokeGroup, ChokeSustain: chokeSustain, Release: release,
				},
				blob: encodeBlob(region.Left, region.Right),
			})
		}
	}
	return copied, pending, headRate, nil
}

// --- verified load and profiling ------------------------------------------

func readBankIndex(bankDir string) (BankIndex, error) {
	var index BankIndex
	path := filepath.Join(bankDir, "bank", "bank.json")
	f, err := os.Open(path)
	if err != nil {
		return index, fmt.Errorf("bank is not ready: cannot read %s: %w", path, err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&index); err != nil {
		return index, fmt.Errorf("bank index is unreadable: %w", err)
	}
	if index.Format != BankFormat || index.ABI != BankABI {
		return index, fmt.Errorf("bank index header mismatch: format %q abi %d, want %q abi %d", index.Format, index.ABI, BankFormat, BankABI)
	}
	if len(index.Samples) == 0 {
		return index, fmt.Errorf("bank index lists no samples")
	}
	return index, nil
}

// VerifyBank is the fail-before-play gate for a built bank: it reads the
// index (refusing unknown fields, a header mismatch, or inconsistent
// counts) and verifies every blob's exact length and SHA-256, including
// attack samples. It returns the verified index.
func VerifyBank(bankDir string) (BankIndex, error) {
	index, err := readBankIndex(bankDir)
	if err != nil {
		return index, err
	}
	if _, err := verifyBankBlobs(bankDir, index); err != nil {
		return index, err
	}
	return index, nil
}

// verifyBankBlobs checks every blob's exact length and SHA-256 through a
// BankPrefetcher, so truncation or corruption refuses before play.
func verifyBankBlobs(bankDir string, index BankIndex) (*instrumentpack.BankPrefetcher, error) {
	if index.SampleRate < 8000 || index.SampleRate > 192000 {
		return nil, fmt.Errorf("bank index sample_rate %d is outside 8000 to 192000 (unready bank metadata)", index.SampleRate)
	}
	if index.SampleCount != len(index.Samples) {
		return nil, fmt.Errorf("bank index sample_count %d, lists %d samples (unready bank metadata)", index.SampleCount, len(index.Samples))
	}
	byKey := map[string]BankSample{}
	required := map[string]string{}
	var wantTotal int64
	for _, s := range index.Samples {
		if s.ID == 0 || s.Frames < 1 || s.Channels < 1 || s.Channels > 2 || s.SampleRate < 8000 || s.SampleRate > 192000 {
			return nil, fmt.Errorf("bank sample %s (%s) has invalid id/frames/channels/rate %d/%d/%d/%d", sampleKey(s.ID), s.Name, s.ID, s.Frames, s.Channels, s.SampleRate)
		}
		want := blobBytes(s.Frames, s.Channels)
		wantTotal += want
		if s.BlobBytes != 0 && s.BlobBytes != want {
			return nil, fmt.Errorf("bank sample %s (%s) blob_bytes %d, frames/channels say %d (unready bank metadata)", sampleKey(s.ID), s.Name, s.BlobBytes, want)
		}
		if sum, err := hex.DecodeString(s.SHA256); err != nil || len(sum) != sha256.Size || s.SHA256 != strings.ToLower(s.SHA256) {
			return nil, fmt.Errorf("bank sample %s (%s) has invalid sha256 %q (unready bank metadata)", sampleKey(s.ID), s.Name, s.SHA256)
		}
		if stdmath.IsNaN(s.AttackPhase) || stdmath.IsInf(s.AttackPhase, 0) || stdmath.IsNaN(s.CorrelationRho) || stdmath.IsInf(s.CorrelationRho, 0) || s.CorrelationRho < -1 || s.CorrelationRho > 1 || s.Take < 0 {
			return nil, fmt.Errorf("bank sample %s (%s) has invalid attack metadata phase=%v rho=%v take=%d (unready bank metadata)", sampleKey(s.ID), s.Name, s.AttackPhase, s.CorrelationRho, s.Take)
		}
		if s.Kind == "attack" {
			if s.Name == "" || s.Channels != 1 {
				return nil, fmt.Errorf("attack bank sample %s has empty name or %d channels, want mono (unready bank metadata)", sampleKey(s.ID), s.Channels)
			}
			if s.SampleRate != index.SampleRate {
				return nil, fmt.Errorf("attack bank sample %s (%s) sample rate %d, bank is %d (wrong rate)", sampleKey(s.ID), s.Name, s.SampleRate, index.SampleRate)
			}
			if s.BlobBytes != want {
				return nil, fmt.Errorf("attack bank sample %s (%s) blob_bytes %d, index says %d (unready bank metadata)", sampleKey(s.ID), s.Name, s.BlobBytes, want)
			}
			if s.Protected && s.Priority != 100 {
				return nil, fmt.Errorf("attack bank sample %s (%s) is protected but priority %d, want 100 (unready bank metadata)", sampleKey(s.ID), s.Name, s.Priority)
			}
			if s.Priority == 100 && !s.Protected {
				return nil, fmt.Errorf("attack bank sample %s (%s) has priority 100 but is not protected (unready bank metadata)", sampleKey(s.ID), s.Name)
			}
		}
		key := sampleKey(s.ID)
		if _, dup := byKey[key]; dup {
			return nil, fmt.Errorf("bank index lists sample %s twice (ID conflict)", key)
		}
		byKey[key] = s
		required[key] = strings.ToLower(s.SHA256)
	}
	if index.TotalBytes != wantTotal {
		return nil, fmt.Errorf("bank index total_bytes %d, samples say %d (unready bank metadata)", index.TotalBytes, wantTotal)
	}
	prefetcher := instrumentpack.NewBankPrefetcher(required)
	err := prefetcher.Prefetch(func(id string) ([]byte, error) {
		s := byKey[id]
		path := filepath.Join(bankDir, "bank", "samples", sampleBlobName(s.ID))
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("missing bank sample blob for %s (%s): %w", id, s.Name, err)
		}
		want := blobBytes(s.Frames, s.Channels)
		if !info.Mode().IsRegular() || info.Size() != want {
			return nil, fmt.Errorf("bank sample %s (%s) is %d bytes, index says %d (truncated or corrupt bank)", id, s.Name, info.Size(), want)
		}
		data, err := func() ([]byte, error) {
			f, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			return io.ReadAll(io.LimitReader(f, want+1))
		}()
		if err != nil {
			return nil, err
		}
		if int64(len(data)) != want {
			return nil, fmt.Errorf("bank sample %s (%s) read %d bytes, index says %d (truncated bank)", id, s.Name, len(data), want)
		}
		return data, nil
	})
	if err != nil {
		return prefetcher, err
	}
	if err := prefetcher.RequireReady(); err != nil {
		return prefetcher, err
	}
	// Blob length and SHA-256 are proven above; only now pin attack IDs to
	// their content, so a truncated or hash-mismatched blob is always
	// reported as such rather than as an ID conflict. For mono attack PCM
	// the blob bytes are the planar float32 bytes, so the content ID is the
	// first eight little-endian bytes of the verified SHA-256.
	for _, s := range index.Samples {
		if s.Kind != "attack" {
			continue
		}
		sum, err := hex.DecodeString(s.SHA256)
		if err != nil || len(sum) < 8 {
			return prefetcher, fmt.Errorf("attack bank sample %s (%s) has invalid sha256 %q (unready bank metadata)", sampleKey(s.ID), s.Name, s.SHA256)
		}
		if contentID := binary.LittleEndian.Uint64(sum[:8]); contentID != s.ID {
			return prefetcher, fmt.Errorf("attack bank sample %s (%s) ID conflict: index id %016x, sha256 content id %016x", sampleKey(s.ID), s.Name, s.ID, contentID)
		}
	}
	return prefetcher, nil
}

// loadVerifiedBank verifies blobs, then decodes and admits every pack under
// packs/ at rate. It returns the index, the first pack's zones and config
// (the render voice), and the ready prefetcher.
func loadVerifiedBank(bankDir string, rate int) (BankIndex, []sample.Zone, sample.InstrumentConfig, *instrumentpack.BankPrefetcher, error) {
	var zones []sample.Zone
	var config sample.InstrumentConfig
	index, err := readBankIndex(bankDir)
	if err != nil {
		return index, nil, config, nil, err
	}
	prefetcher, err := verifyBankBlobs(bankDir, index)
	if err != nil {
		return index, nil, config, prefetcher, err
	}
	packsDir := filepath.Join(bankDir, "packs")
	entries, err := os.ReadDir(packsDir)
	if err != nil {
		return index, nil, config, prefetcher, fmt.Errorf("bank is not ready: cannot read packs: %w", err)
	}
	var packNames []string
	for _, e := range entries {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(packsDir, e.Name(), "manifest.json")); err == nil {
				packNames = append(packNames, e.Name())
			}
		}
	}
	sort.Strings(packNames)
	if len(packNames) == 0 {
		return index, nil, config, prefetcher, fmt.Errorf("bank is not ready: no packs under packs/")
	}
	for i, name := range packNames {
		pk, err := instrumentpack.Open(filepath.Join(packsDir, name), "manifest.json", "")
		if err != nil {
			return index, nil, config, prefetcher, fmt.Errorf("bank pack %s: %w", name, err)
		}
		prepared, err := pk.Decode(rate)
		if err != nil {
			return index, nil, config, prefetcher, fmt.Errorf("bank pack %s does not decode at %d Hz: %w", name, rate, err)
		}
		if i == 0 {
			zones = prepared.Zones
			config = prepared.Manifest.Config
		}
	}
	if err := prefetcher.RequireReady(); err != nil {
		return index, nil, config, prefetcher, err
	}
	return index, zones, config, prefetcher, nil
}

func bankDirBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

type profileEvent struct {
	block int
	note  uint8
	vel   uint8
}

// RunProfile verifies the bank at bankDir (refusing unready or truncated
// banks before any sound), then renders it through a sampler instrument in
// blockFrames blocks at sampleRate for durationSec, timing every block.
// missed_deadlines counts blocks slower than one block of audio
// (blockFrames/sampleRate seconds; 2.666... ms at 48 kHz / 128 frames).
// callback_allocs is the malloc delta across the timed render loop after a
// warm-up block, so a well-behaved instrument reports zero.
func RunProfile(bankDir string, sampleRate, blockFrames int, durationSec float64) (ProfileReport, error) {
	var report ProfileReport
	if sampleRate == 0 {
		sampleRate = defaultRate
	}
	if sampleRate < 8000 || sampleRate > 192000 {
		return report, fmt.Errorf("sample rate %d is outside 8000 to 192000", sampleRate)
	}
	if blockFrames <= 0 {
		blockFrames = 128
	}
	if durationSec <= 0 {
		durationSec = 0.25
	}
	start := time.Now()
	_, zones, config, prefetcher, err := loadVerifiedBank(bankDir, sampleRate)
	coldMS := float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		return report, err
	}
	if err := prefetcher.RequireReady(); err != nil {
		return report, err
	}
	report.Ready = true
	report.SampleRate = sampleRate
	report.BlockFrames = blockFrames
	report.ColdLoadMS = coldMS
	report.BankBytes = bankDirBytes(bankDir)
	var heap runtime.MemStats
	runtime.ReadMemStats(&heap)
	report.HeapBytes = heap.HeapAlloc

	instrument, err := sample.NewInstrument(sampleRate, zones, config)
	if err != nil {
		return report, fmt.Errorf("bank zones do not admit at %d Hz: %w", sampleRate, err)
	}
	// Deterministic trigger schedule over distinct attack notes.
	var notes []uint8
	seenNote := map[uint8]bool{}
	var chokeNotes []uint8
	for _, z := range zones {
		if z.Release || z.Gain == 0 {
			continue
		}
		if !seenNote[z.KeyLow] {
			seenNote[z.KeyLow] = true
			notes = append(notes, z.KeyLow)
		}
		if z.ChokeGroup != 0 && !z.ChokeSustain {
			found := false
			for _, n := range chokeNotes {
				if n == z.KeyLow {
					found = true
				}
			}
			if !found {
				chokeNotes = append(chokeNotes, z.KeyLow)
			}
		}
	}
	if len(notes) == 0 {
		return report, fmt.Errorf("bank has no attack zones to profile")
	}
	totalBlocks := int(durationSec * float64(sampleRate) / float64(blockFrames))
	if totalBlocks < 1 {
		totalBlocks = 1
	}
	if totalBlocks > 200000 {
		totalBlocks = 200000
	}
	report.Blocks = totalBlocks
	var events []profileEvent
	velocities := []uint8{112, 64, 127, 80}
	for b := 8; b < totalBlocks; b += 8 {
		note := notes[(b/8)%len(notes)]
		events = append(events, profileEvent{block: b, note: note, vel: velocities[(b/8)%len(velocities)]})
	}
	for _, cn := range chokeNotes {
		events = append(events, profileEvent{block: totalBlocks / 2, note: cn, vel: 96})
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].block < events[j].block })

	left := make([]float32, blockFrames)
	right := make([]float32, blockFrames)
	// Warm up off the clock: bank preparation, first-touch pages, JIT-free
	// paths (Go has none, but allocation behaviour settles).
	for i := 0; i < 4; i++ {
		instrument.Render(left, right)
	}
	if _, err := instrument.NoteOn(notes[0], 112); err == nil {
		instrument.Render(left, right)
	}

	durations := make([]float64, totalBlocks)
	steals := 0
	ev := 0
	voices := config.Voices
	if voices < 1 {
		voices = 16
	}
	budgetMS := float64(blockFrames) / float64(sampleRate) * 1000
	missed := 0
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for b := 0; b < totalBlocks; b++ {
		t0 := time.Now()
		for ev < len(events) && events[ev].block == b {
			if instrument.ActiveVoices() >= voices {
				steals++
			}
			_, _ = instrument.NoteOn(events[ev].note, events[ev].vel)
			ev++
		}
		instrument.Render(left, right)
		d := float64(time.Since(t0).Microseconds()) / 1000
		durations[b] = d
		if d > budgetMS {
			missed++
		}
	}
	runtime.ReadMemStats(&after)
	report.CallbackAllocs = int64(after.Mallocs - before.Mallocs)
	report.HeapBytes = after.HeapAlloc
	report.VoiceSteals = steals
	report.MissedDeadlines = missed
	sorted := append([]float64(nil), durations...)
	sort.Float64s(sorted)
	report.WorstBlockMS = sorted[len(sorted)-1]
	p99Index := int(float64(len(sorted))*0.99 + 0.999999)
	if p99Index >= len(sorted) {
		p99Index = len(sorted) - 1
	}
	if p99Index < 0 {
		p99Index = 0
	}
	report.P99BlockMS = sorted[p99Index]
	// Keep the instrument reachable until after the alloc snapshot so the
	// compiler cannot sink the loop; the buffers carry the rendered sums.
	var sink float32
	for _, v := range left {
		sink += v
	}
	_ = sink
	return report, nil
}
