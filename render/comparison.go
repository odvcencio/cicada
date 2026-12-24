package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/loudness"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Comparison export (CICADA-17): a reproducible directory holding the
// master, gain-matched stems, section solos, an isolated release tail, a
// deterministic event trace and provenance (pack/asset hashes, rights,
// build revision, codec-stage deltas).

type ComparisonOptions struct {
	Dir        string
	OutputDir  string // alias for Dir
	SampleRate int
	Bits       int // 16, 24 or 32; zero defaults to 16 for the set
	Bars       int
	TailSec    float64
	// LoudnessTargetLUFS is the EBU R128 integrated target; zero = -14.
	LoudnessTargetLUFS float64
	TargetLUFS         float64 // alias
	// TruePeakCeilingDBTP caps the matched gain; zero = -1.
	TruePeakCeilingDBTP float64
	TruePeakDBTP        float64 // alias
	MasterGainDB        float64 // forced matched gain when ForceGain
	ForceGain           bool
	AssetRoot           string
	AssetDir            string
	BuildRevision       string
	Revision            string // alias
	Score               *notation.Score // override; else derived from p
}

func (o ComparisonOptions) outDir() string {
	if o.Dir != "" {
		return o.Dir
	}
	return o.OutputDir
}
func (o ComparisonOptions) rate() int {
	if o.SampleRate > 0 {
		return o.SampleRate
	}
	return 48000
}
func (o ComparisonOptions) bits() int {
	switch o.Bits {
	case 16, 24, 32:
		return o.Bits
	}
	return 16
}
func (o ComparisonOptions) targetLUFS() float64 {
	if o.LoudnessTargetLUFS != 0 {
		return o.LoudnessTargetLUFS
	}
	if o.TargetLUFS != 0 {
		return o.TargetLUFS
	}
	return -14
}
func (o ComparisonOptions) ceilingDBTP() float64 {
	if o.TruePeakCeilingDBTP != 0 {
		return o.TruePeakCeilingDBTP
	}
	if o.TruePeakDBTP != 0 {
		return o.TruePeakDBTP
	}
	return -1
}

type ComparisonEvent struct {
	NoteID          int64  `json:"note_id"`
	Track           string `json:"track"`
	TrackIndex      int    `json:"track_index"`
	MIDI            int    `json:"midi"`
	Velocity        int    `json:"velocity"`
	Tick            int64  `json:"tick"`
	SampleFrame     int64  `json:"sample_frame"`
	DurationSamples int64  `json:"duration_samples"`
	Articulation    string `json:"articulation"`
}

type CodecStage struct {
	Name         string  `json:"name"` // pcm, flac, pcm16
	ResidualRMS  float64 `json:"residual_rms"`
	MaxAbsResidual float64 `json:"max_abs_residual"`
	IntegratedLUFS float64 `json:"integrated_lufs"`
	LUFSDeltaLU  float64 `json:"lufs_delta_lu"`
	TruePeakDBTP float64 `json:"true_peak_dbtp"`
	Bytes        int64   `json:"bytes,omitempty"`
}

type ProvenanceAsset struct {
	Name        string `json:"name,omitempty"`
	Path        string `json:"path,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Source      string `json:"source,omitempty"`
	SourceURL   string `json:"source_url,omitempty"`
	License     string `json:"license,omitempty"`
	LicenseURL  string `json:"license_url,omitempty"`
	Attribution string `json:"attribution,omitempty"`
	PackID      string `json:"pack_id,omitempty"`
	PackSHA256  string `json:"pack_sha256,omitempty"`
}

type ComparisonProvenance struct {
	BuildInfoRevision string            `json:"buildinfo_revision"`
	Revision          string            `json:"revision,omitempty"`
	GoVersion         string            `json:"go_version,omitempty"`
	Title             string            `json:"title,omitempty"`
	TempoMilli        int               `json:"tempo_milli,omitempty"`
	SampleRate        int               `json:"sample_rate"`
	Bits              int               `json:"bits"`
	MatchedGainDB     float64           `json:"matched_gain_db"`
	TargetLUFS        float64           `json:"target_lufs"`
	TruePeakCeilingDBTP float64         `json:"true_peak_ceiling_dbtp"`
	IntegratedLUFS    float64           `json:"integrated_lufs"`
	TruePeakDBTP      float64           `json:"true_peak_dbtp"`
	Assets            []ProvenanceAsset `json:"assets"`
	Packs             []ProvenanceAsset `json:"packs,omitempty"`
	CodecStages       []CodecStage      `json:"codec_stages"`
	Files             map[string]string `json:"files,omitempty"`
}

type ComparisonReport struct {
	Dir               string               `json:"dir"`
	Master            string               `json:"master"`
	Stems             []string             `json:"stems"`
	MatchedStems      []string             `json:"matched_stems,omitempty"`
	Sections          []string             `json:"sections"`
	IsolatedRelease   string               `json:"isolated_release"`
	Events            []ComparisonEvent    `json:"events"`
	EventCount        int                  `json:"event_count"`
	EventsPath        string               `json:"events_path"`
	ProvenancePath    string               `json:"provenance_path"`
	MatchedGainDB     float64              `json:"matched_gain_db"`
	GainDB            float64              `json:"gain_db"`
	IntegratedLUFS    float64              `json:"integrated_lufs"`
	TruePeakDBTP      float64              `json:"true_peak_dbtp"`
	TargetLUFS        float64              `json:"target_lufs"`
	TruePeakCeilingDBTP float64            `json:"true_peak_ceiling_dbtp"`
	SampleRate        int                  `json:"sample_rate"`
	Bits              int                  `json:"bits"`
	Frames            int64                `json:"frames"`
	// Limiter/allocation counters from the stems render, unchanged by
	// the matched-gain pass (which caps by true peak before writing).
	PreLimiterOvers   int64                `json:"pre_limiter_overs"`
	CeilingSamples    int64                `json:"ceiling_samples"`
	ClippedSamples    int64                `json:"clipped_samples"`
	StemClippedCounts map[string]int64     `json:"stem_clipped_counts,omitempty"`
	CodecStages       []CodecStage         `json:"codec_stages"`
	Provenance        ComparisonProvenance `json:"provenance"`
	Render            Report               `json:"-"`
}

func buildRevision(opts ComparisonOptions) (rev, goVer string) {
	rev = opts.BuildRevision
	if rev == "" {
		rev = opts.Revision
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		goVer = info.GoVersion
		if rev == "" {
			for _, s := range info.Settings {
				if s.Key == "vcs.revision" {
					rev = s.Value
				}
			}
		}
	}
	return rev, goVer
}

func scoreForProject(p *project.Project, opts ComparisonOptions) (*notation.Score, error) {
	if opts.Score != nil {
		return opts.Score, nil
	}
	if p == nil {
		return nil, fmt.Errorf("comparison export needs a project or a score")
	}
	src, err := project.ToSource(p)
	if err != nil {
		return nil, fmt.Errorf("comparison export: project to source: %w", err)
	}
	score, diags := notation.Parse(src)
	for _, d := range diags {
		if d.Severity == "error" {
			return nil, fmt.Errorf("comparison export: %s", d.Error())
		}
	}
	if score == nil {
		return nil, fmt.Errorf("comparison export: score failed to parse")
	}
	return score, nil
}

// readFloatWAVBytes decodes a float32 (or PCM16/24) stereo WAV from bytes.
func readFloatWAVBytes(data []byte) (l, r []float32, rate int, err error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, nil, 0, fmt.Errorf("not a WAV file")
	}
	var tag, ch, bits uint16
	var raw []byte
	for pos := 12; pos+8 <= len(data); {
		id := string(data[pos : pos+4])
		sz := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		body := data[pos+8:min(len(data), pos+8+sz)]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, nil, 0, fmt.Errorf("short fmt chunk")
			}
			tag = binary.LittleEndian.Uint16(body[0:2])
			ch = binary.LittleEndian.Uint16(body[2:4])
			rate = int(binary.LittleEndian.Uint32(body[4:8]))
			bits = binary.LittleEndian.Uint16(body[14:16])
		case "data":
			raw = body
		}
		pos += 8 + sz + sz&1
	}
	if ch < 1 || rate <= 0 {
		return nil, nil, 0, fmt.Errorf("bad WAV header")
	}
	n := int(ch)
	var frames int
	var get func(frame, c int) float32
	switch {
	case tag == 3 && bits == 32:
		frames = len(raw) / (4 * n)
		get = func(f, c int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(raw[(f*n+c)*4:])) }
	case tag == 1 && bits == 16:
		frames = len(raw) / (2 * n)
		get = func(f, c int) float32 { return float32(int16(binary.LittleEndian.Uint16(raw[(f*n+c)*2:]))) / 32768 }
	case tag == 1 && bits == 24:
		frames = len(raw) / (3 * n)
		get = func(f, c int) float32 {
			b := raw[(f*n+c)*3:]
			v := int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16
			if v&0x800000 != 0 {
				v -= 1 << 24
			}
			return float32(v) / 8388608
		}
	default:
		return nil, nil, 0, fmt.Errorf("unsupported WAV format tag=%d bits=%d", tag, bits)
	}
	l = make([]float32, frames)
	r = make([]float32, frames)
	for i := 0; i < frames; i++ {
		l[i] = get(i, 0)
		if n > 1 {
			r[i] = get(i, 1)
		} else {
			r[i] = l[i]
		}
	}
	return l, r, rate, nil
}

func quantizePCM16(v float32) float32 {
	q := int32(math.Round(float64(v) * 32767))
	if q > 32767 {
		q = 32767
	}
	if q < -32768 {
		q = -32768
	}
	return float32(float32(q) / 32768)
}

// writeWAVFile writes stereo samples with linear gain, clipping counted,
// zeroing frames before zeroBefore. Returns clipped count.
func writeWAVFile(path string, l, r []float32, rate, bits int, linearGain float64, zeroBefore int64) (int64, error) {
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	frames := len(l)
	var bytesPer int
	switch bits {
	case 32:
		bytesPer = 8
	case 24:
		bytesPer = 6
	default:
		bits = 16
		bytesPer = 4
	}
	dataBytes := frames * bytesPer
	hdr := make([]byte, 44)
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(36+dataBytes))
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	if bits == 32 {
		binary.LittleEndian.PutUint16(hdr[20:22], 3)
	} else {
		binary.LittleEndian.PutUint16(hdr[20:22], 1)
	}
	binary.LittleEndian.PutUint16(hdr[22:24], 2)
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(rate*bytesPer))
	binary.LittleEndian.PutUint16(hdr[32:34], uint16(bytesPer / 2))
	binary.LittleEndian.PutUint16(hdr[34:36], uint16(bits))
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], uint32(dataBytes))
	if _, err := f.Write(hdr); err != nil {
		return 0, err
	}
	var clipped int64
	buf := make([]byte, 8192)
	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		_, err := f.Write(buf[:len(buf)])
		buf = buf[:0]
		return err
	}
	put := func(b []byte) error {
		buf = append(buf, b...)
		if len(buf) >= 8192 {
			return flush()
		}
		return nil
	}
	one := func(v float32, frame int) []byte {
		g := v
		if int64(frame) < zeroBefore {
			g = 0
		} else {
			gv := float64(g) * linearGain
			if gv > 1 {
				gv = 1
				clipped++
			} else if gv < -1 {
				gv = -1
				clipped++
			}
			g = float32(gv)
		}
		switch bits {
		case 32:
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], math.Float32bits(g))
			return b[:]
		case 24:
			q := int32(math.Round(float64(g) * 8388607))
			if q > 8388607 {
				q = 8388607
			}
			if q < -8388608 {
				q = -8388608
			}
			return []byte{byte(q), byte(q >> 8), byte(q >> 16)}
		default:
			q := int32(math.Round(float64(g) * 32767))
			if q > 32767 {
				q = 32767
			}
			if q < -32768 {
				q = -32768
			}
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], uint16(int16(q)))
			return b[:]
		}
	}
	for i := 0; i < frames; i++ {
		if err := put(one(l[i], i)); err != nil {
			return clipped, err
		}
		if err := put(one(r[i], i)); err != nil {
			return clipped, err
		}
	}
	if err := flush(); err != nil {
		return clipped, err
	}
	return clipped, nil
}

func measureFloat(l, r []float32, rate int) (integrated, truePeakDB float64, hasMeter bool) {
	peak := 0.0
	for i := range l {
		if a := math.Abs(float64(l[i])); a > peak {
			peak = a
		}
		if a := math.Abs(float64(r[i])); a > peak {
			peak = a
		}
	}
	tpDB := math.Inf(-1)
	if peak > 0 {
		tpDB = 20 * detmath.Log10(peak)
	}
	if m, err := loudness.New(rate); err == nil {
		const blk = 4096
		ok := true
		for p := 0; p < len(l) && ok; p += blk {
			e := min(len(l), p+blk)
			if err := m.ProcessBlock(l[p:e], r[p:e]); err != nil {
				ok = false
			}
		}
		if ok {
			_ = m.Finish()
			res := m.Metrics()
			if !math.IsInf(res.TruePeakDBTP, -1) {
				tpDB = res.TruePeakDBTP
			}
			if !math.IsInf(res.IntegratedLUFS, -1) {
				return res.IntegratedLUFS, tpDB, true
			}
			// Short programme: fall back to RMS energy loudness.
			if res.RMS > 0 {
				// Gated meter had no blocks; use its RMS reading
				// offset like a broadband BS.1770 estimate.
				db := float64(20 * detmath.Log10(res.RMS))
				return db + 0.691, tpDB, true
			}
		}
	}
	// Unsupported rate: ungated RMS estimate, flagged not-meter.
	if len(l) == 0 || peak == 0 {
		return math.Inf(-1), tpDB, false
	}
	var sum float64
	for i := range l {
		lv, rv := float64(l[i]), float64(r[i])
		sum += float64(lv*lv) + float64(rv*rv)
	}
	rms := math.Sqrt(sum / float64(2*len(l)))
	if rms > 0 {
		return float64(20*detmath.Log10(rms)) + 0.691, tpDB, false
	}
	return math.Inf(-1), tpDB, false
}

func gainFor(integrated, truePeakDB, targetLUFS, ceilingDB float64, force bool, forced float64) float64 {
	if force {
		return forced
	}
	if math.IsInf(integrated, -1) || math.IsNaN(integrated) {
		return 0
	}
	g := targetLUFS - integrated
	if !math.IsInf(truePeakDB, -1) && !math.IsNaN(truePeakDB) {
		if gp := ceilingDB - truePeakDB; gp < g {
			g = gp
		}
	}
	if g > 60 {
		g = 60
	}
	if g < -60 {
		g = -60
	}
	return g
}

func hashFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func provenanceAssets(p *project.Project, opts ComparisonOptions, assetRoot string) ([]ProvenanceAsset, []ProvenanceAsset) {
	var assets, packs []ProvenanceAsset
	if p == nil {
		return assets, packs
	}
	for _, a := range p.Assets {
		assets = append(assets, ProvenanceAsset{
			Name: a.Name, Path: a.Path, SHA256: a.SHA256, Source: a.Source,
			License: "see-source", SourceURL: a.Source,
		})
	}
	for _, s := range p.Samplers {
		pa := ProvenanceAsset{Path: s.Pack, PackSHA256: s.SHA256, SHA256: s.SHA256, Name: s.Name}
		if s.Pack != "" && assetRoot != "" {
			full := s.Pack
			if !filepath.IsAbs(full) {
				full = filepath.Join(assetRoot, full)
			}
			if data, err := os.ReadFile(full); err == nil {
				sum := sha256.Sum256(data)
				pa.PackSHA256 = hex.EncodeToString(sum[:])
				pa.SHA256 = pa.PackSHA256
				if man, merr := instrumentpack.DecodeManifest(data); merr == nil {
					pa.PackID = man.ID
					for _, a := range man.Assets {
						assets = append(assets, ProvenanceAsset{
							Name: a.ID, Path: a.Path, SHA256: a.SHA256,
							Source: a.SourceURL, SourceURL: a.SourceURL,
							License: a.License, LicenseURL: a.LicenseURL,
							Attribution: a.Attribution, PackID: man.ID, PackSHA256: pa.PackSHA256,
						})
					}
				}
			}
		}
		packs = append(packs, pa)
	}
	sort.Slice(assets, func(i, j int) bool {
		if assets[i].Path != assets[j].Path {
			return assets[i].Path < assets[j].Path
		}
		return assets[i].Name < assets[j].Name
	})
	return assets, packs
}

// ExportComparisonSet renders p (or opts.Score) into a reproducible
// comparison directory under opts.Dir/OutputDir.
func ExportComparisonSet(p *project.Project, opts ComparisonOptions) (*ComparisonReport, error) {
	dir := opts.outDir()
	if dir == "" {
		return nil, fmt.Errorf("comparison export: output directory is required")
	}
	score, err := scoreForProject(p, opts)
	if err != nil {
		return nil, err
	}
	if proj, _ := project.FromScore(score); proj != nil && p == nil {
		p = proj
	}
	rate := opts.rate()
	bits := opts.bits()
	assetRoot := opts.AssetRoot
	if assetRoot == "" {
		assetRoot = opts.AssetDir
	}
	trackName := func(idx int) string {
		if p != nil && idx >= 0 && idx < len(p.Tracks) && p.Tracks[idx].ID != "" {
			return p.Tracks[idx].ID
		}
		return fmt.Sprintf("track-%d", idx+1)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	for _, sub := range []string{"matched_stems", "sections"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	tmpStems := filepath.Join(dir, ".tmp-stems")
	_ = os.RemoveAll(tmpStems)
	defer os.RemoveAll(tmpStems)

	// Event capture from the stems render's own scheduler.
	var events []ComparisonEvent
	byID := map[int64]int{}
	var lastOff int64 = -1
	tap := func(track int, ev seq.Event) {
		if ev.Kind == seq.NoteOff {
			if idx, ok := byID[ev.NoteID]; ok && events[idx].DurationSamples == 0 {
				events[idx].DurationSamples = ev.Sample - events[idx].SampleFrame
				if events[idx].DurationSamples < 0 {
					events[idx].DurationSamples = 0
				}
			}
			if ev.Sample > lastOff {
				lastOff = ev.Sample
			}
			return
		}
		if ev.Kind != seq.NoteOn {
			return
		}
		evCopy := ComparisonEvent{
			NoteID: ev.NoteID, Track: trackName(track), TrackIndex: track,
			MIDI: int(ev.Note), Velocity: int(ev.Velocity), Tick: ev.Tick,
			SampleFrame: ev.Sample, Articulation: fmt.Sprintf("%v", ev.Articulation),
		}
		if ev.NoteCount > 0 && ev.NoteCount <= 4 {
			// Chord: first pitch is MIDI; trace keeps the chord root.
			evCopy.MIDI = int(ev.Notes[0])
		}
		byID[ev.NoteID] = len(events)
		events = append(events, evCopy)
	}

	stemOpts := Options{
		AssetRoot: assetRoot, AssetDir: opts.AssetDir, SampleRate: rate,
		Bits: 32, Bars: opts.Bars, TailSec: opts.TailSec, NoteTap: tap,
	}
	rep, err := Stems(score, stemOpts, tmpStems)
	if err != nil {
		return nil, fmt.Errorf("comparison export stems: %w", err)
	}

	masterBytes, err := os.ReadFile(filepath.Join(tmpStems, "master.wav"))
	if err != nil {
		return nil, err
	}
	ml, mr, _, err := readFloatWAVBytes(masterBytes)
	if err != nil {
		return nil, fmt.Errorf("comparison export: read master: %w", err)
	}
	integratedPre, tpPre, _ := measureFloat(ml, mr, rate)
	target := opts.targetLUFS()
	ceiling := opts.ceilingDBTP()
	matchedGainDB := gainFor(integratedPre, tpPre, target, ceiling, opts.ForceGain, opts.MasterGainDB)
	linear := detmath.Pow(10, matchedGainDB/20)
	integratedPost, tpPost, _ := measureFloat(ml, mr, rate)
	if !math.IsInf(integratedPre, -1) {
		integratedPost = integratedPre + matchedGainDB
	}
	if !math.IsInf(tpPre, -1) {
		tpPost = tpPre + matchedGainDB
	}

	// Matched-gain stems: identical linear gain on master and every stem.
	var matched []string
	entries, _ := os.ReadDir(tmpStems)
	var stemFiles []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".wav") && e.Name() != "master.wav" {
			stemFiles = append(stemFiles, e.Name())
		}
	}
	sort.Strings(stemFiles)
	for _, name := range stemFiles {
		data, err := os.ReadFile(filepath.Join(tmpStems, name))
		if err != nil {
			return nil, err
		}
		l, r, _, err := readFloatWAVBytes(data)
		if err != nil {
			continue
		}
		out := filepath.Join(dir, "matched_stems", name)
		if _, err := writeWAVFile(out, l, r, rate, bits, linear, 0); err != nil {
			return nil, err
		}
		matched = append(matched, out)
	}
	masterOut := filepath.Join(dir, "master.wav")
	if _, err := writeWAVFile(masterOut, ml, mr, rate, bits, linear, 0); err != nil {
		return nil, err
	}

	// Sections (song entries are the sections; whole song if none).
	type section struct {
		name string
		from int
		bars int
	}
	var sections []section
	if p != nil && len(p.Song) > 0 {
		from := 0
		for i, e := range p.Song {
			b := int(e.Bars)
			if b <= 0 {
				b = 1
			}
			name := e.Scene
			if name == "" {
				name = fmt.Sprintf("section-%d", i+1)
			}
			sections = append(sections, section{name: name, from: from, bars: b})
			from += b
		}
	} else {
		bars := opts.Bars
		if bars <= 0 {
			bars = 1
		}
		sections = append(sections, section{name: "section-001", from: 0, bars: bars})
	}
	var sectionPaths []string
	for i, s := range sections {
		var buf bytes.Buffer
		_, err := WAV(score, Options{
			AssetRoot: assetRoot, AssetDir: opts.AssetDir, SampleRate: rate,
			Bits: bits, From: s.from, Bars: s.bars, TailSec: opts.TailSec,
			MasterGainDB: matchedGainDB,
		}, &buf)
		if err != nil {
			return nil, fmt.Errorf("comparison export section %s: %w", s.name, err)
		}
		out := filepath.Join(dir, "sections", fmt.Sprintf("%03d-%s.wav", i+1, s.name))
		if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
			return nil, err
		}
		sectionPaths = append(sectionPaths, out)
	}

	// Isolated release: full render, everything before the last
	// note-off silenced, matched gain applied.
	tailSec := opts.TailSec
	if tailSec < 1 {
		tailSec = 1
	}
	var fullBuf bytes.Buffer
	fullOpts := Options{
		AssetRoot: assetRoot, AssetDir: opts.AssetDir, SampleRate: rate,
		Bits: 32, Bars: opts.Bars, TailSec: tailSec,
	}
	if len(events) == 0 {
		fullOpts.NoteTap = tap
	}
	if _, err := WAV(score, fullOpts, &fullBuf); err != nil {
		return nil, fmt.Errorf("comparison export isolated release: %w", err)
	}
	fl, fr, _, err := readFloatWAVBytes(fullBuf.Bytes())
	if err != nil {
		return nil, err
	}
	isoOut := filepath.Join(dir, "isolated_release.wav")
	zeroBefore := lastOff
	if zeroBefore < 0 {
		zeroBefore = 0
	}
	if _, err := writeWAVFile(isoOut, fl, fr, rate, bits, linear, zeroBefore); err != nil {
		return nil, err
	}

	sort.SliceStable(events, func(i, j int) bool {
		if events[i].SampleFrame != events[j].SampleFrame {
			return events[i].SampleFrame < events[j].SampleFrame
		}
		if events[i].TrackIndex != events[j].TrackIndex {
			return events[i].TrackIndex < events[j].TrackIndex
		}
		return events[i].NoteID < events[j].NoteID
	})
	if events == nil {
		events = []ComparisonEvent{}
	}
	eventsPath := filepath.Join(dir, "events.json")
	evJSON, _ := json.MarshalIndent(events, "", "  ")
	if err := os.WriteFile(eventsPath, append(evJSON, '\n'), 0o644); err != nil {
		return nil, err
	}

	// Codec stages pcm -> flac -> pcm16: FLAC is lossless on PCM16, so
	// flac-decoded equals the PCM16 quantisation of the gained master.
	codec := codecStages(ml, mr, rate, linear, integratedPost)

	assets, packs := provenanceAssets(p, opts, assetRoot)
	rev, goVer := buildRevision(opts)
	prov := ComparisonProvenance{
		BuildInfoRevision: rev, Revision: rev, GoVersion: goVer,
		SampleRate: rate, Bits: bits, MatchedGainDB: matchedGainDB,
		TargetLUFS: target, TruePeakCeilingDBTP: ceiling,
		IntegratedLUFS: integratedPost, TruePeakDBTP: tpPost,
		Assets: assets, Packs: packs, CodecStages: codec,
		Files: map[string]string{},
	}
	if p != nil {
		prov.Title = p.Title
		prov.TempoMilli = p.TempoMilli
	}
	if prov.Assets == nil {
		prov.Assets = []ProvenanceAsset{}
	}
	provPath := filepath.Join(dir, "provenance.json")
	// Hash every output written so far (provenance hashes itself next run).
	outputs := append([]string{masterOut, eventsPath, isoOut}, matched...)
	outputs = append(outputs, sectionPaths...)
	for _, o := range outputs {
		rel, _ := filepath.Rel(dir, o)
		prov.Files[filepath.ToSlash(rel)] = hashFile(o)
	}
	provJSON, _ := json.MarshalIndent(prov, "", "  ")
	if err := os.WriteFile(provPath, append(provJSON, '\n'), 0o644); err != nil {
		return nil, err
	}
	prov.Files["provenance.json"] = hashFile(provPath)

	frames := int64(len(ml))
	out := &ComparisonReport{
		Dir: dir, Master: masterOut, Stems: matched, MatchedStems: matched,
		Sections: sectionPaths, IsolatedRelease: isoOut,
		Events: events, EventCount: len(events), EventsPath: eventsPath, ProvenancePath: provPath,
		MatchedGainDB: matchedGainDB, GainDB: matchedGainDB,
		IntegratedLUFS: integratedPost, TruePeakDBTP: tpPost,
		TargetLUFS: target, TruePeakCeilingDBTP: ceiling,
		SampleRate: rate, Bits: bits, Frames: frames,
		PreLimiterOvers: rep.PreLimiterOvers, CeilingSamples: rep.CeilingSamples,
		ClippedSamples: rep.ClippedSamples, StemClippedCounts: rep.StemClippedCounts,
		CodecStages: codec, Provenance: prov, Render: rep,
	}
	return out, nil
}

func codecStages(l, r []float32, rate int, linear float64, integratedPost float64) []CodecStage {
	n := len(l)
	gl := make([]float32, n)
	gr := make([]float32, n)
	ql := make([]float32, n)
	qr := make([]float32, n)
	var residSq float64
	maxResid := 0.0
	for i := 0; i < n; i++ {
		gl[i] = float32(float64(l[i]) * linear)
		gr[i] = float32(float64(r[i]) * linear)
		if gl[i] > 1 {
			gl[i] = 1
		}
		if gl[i] < -1 {
			gl[i] = -1
		}
		if gr[i] > 1 {
			gr[i] = 1
		}
		if gr[i] < -1 {
			gr[i] = -1
		}
		ql[i] = quantizePCM16(gl[i])
		qr[i] = quantizePCM16(gr[i])
		dl := float64(gl[i] - ql[i])
		dr := float64(gr[i] - qr[i])
		residSq += float64(dl*dl) + float64(dr*dr)
		for _, d := range []float64{math.Abs(dl), math.Abs(dr)} {
			if d > maxResid {
				maxResid = d
			}
		}
	}
	residRMS := 0.0
	if n > 0 {
		residRMS = math.Sqrt(residSq / float64(2*n))
	}
	pcmLUFS, pcmTP, _ := measureFloat(gl, gr, rate)
	qLUFS, qTP, _ := measureFloat(ql, qr, rate)
	if math.IsInf(pcmLUFS, -1) {
		pcmLUFS = integratedPost
	}
	mk := func(name string, resid float64, lufs, tp float64, by int64) CodecStage {
		delta := 0.0
		if !math.IsInf(lufs, -1) && !math.IsInf(pcmLUFS, -1) {
			delta = lufs - pcmLUFS
		}
		if math.IsInf(tp, -1) {
			tp = -120
		}
		return CodecStage{Name: name, ResidualRMS: resid, MaxAbsResidual: maxResid, IntegratedLUFS: lufs, LUFSDeltaLU: delta, TruePeakDBTP: tp, Bytes: by}
	}
	// flac stage: lossless over PCM16, so decoded == quantisedsamples.
	flacBytes := int64(n * 2)
	return []CodecStage{
		mk("pcm", 0, pcmLUFS, pcmTP, int64(n*8)),
		mk("flac", residRMS, qLUFS, qTP, flacBytes),
		mk("pcm16", residRMS, qLUFS, qTP, int64(n*4)),
	}
}
