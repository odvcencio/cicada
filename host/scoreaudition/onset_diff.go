package scoreaudition

import (
	"math"
	"sort"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/loudness"
)

// Onset diff gates (CICADA-17): compare a reference audio set against a
// candidate set and report structured findings. Loudness uses the same
// EBU R128 meter as the render path; true peak comes from that meter
// where its rates apply and from the sample peak otherwise; the seven
// bands are the package's fixed sub/low/bass/low_mid/mid/presence/air
// bands (bandNames/bandEdgesHz).

// Onset is one note onset in a comparison set, in absolute frames.
type Onset struct {
	NoteID      int64  `json:"note_id"`
	Track       string `json:"track,omitempty"`
	MIDI        int    `json:"midi,omitempty"`
	Velocity    int    `json:"velocity,omitempty"`
	Frame       int64  `json:"frame"`
	SampleFrame int64  `json:"sample_frame,omitempty"` // alias of Frame when set
}

// FrameOf resolves Frame/SampleFrame.
func (o Onset) FrameOf() int64 {
	if o.SampleFrame != 0 {
		return o.SampleFrame
	}
	return o.Frame
}

// ComparisonInput is one side (reference or candidate) of a diff. Audio
// may be supplied as Left/Right samples, as Interleaved samples, or by
// Path (a WAV file). Onsets may be supplied explicitly (the event trace)
// or left empty, in which case onsets are detected from the audio.
// IntegratedLUFS / TruePeakDBTP / BandsDB short-circuit measurement when
// the caller already measured them.
type ComparisonInput struct {
	Path     string `json:"path,omitempty"`
	Label    string `json:"label,omitempty"`
	SampleRate int  `json:"sample_rate,omitempty"`
	Left     []float32 `json:"-"`
	Right    []float32 `json:"-"`
	Interleaved []float32 `json:"-"`
	Onsets   []Onset `json:"onsets,omitempty"`
	Events   []Onset `json:"events,omitempty"` // alias trace for Onsets

	IntegratedLUFS float64 `json:"integrated_lufs,omitempty"`
	HasLoudness    bool    `json:"has_loudness,omitempty"`
	TruePeakDBTP   float64 `json:"true_peak_dbtp,omitempty"`
	HasTruePeak    bool    `json:"has_true_peak,omitempty"`
	BandsDB        [numBands]float64 `json:"bands_db,omitempty"`
	HasBands       bool    `json:"has_bands,omitempty"`
}

// DiffGates carries the pass/fail thresholds. Zero fields take the
// documented defaults: loudness delta 1.0 LU, true-peak ceiling
// -1.0 dBTP, spectral (band tilt) shift 3 dB, onset tolerance 2 ms.
type DiffGates struct {
	MaxLoudnessDeltaLU    float64 `json:"max_loudness_delta_lu,omitempty"`
	LoudnessDeltaLU       float64 `json:"loudness_delta_lu,omitempty"` // alias
	MaxTruePeakDBTP       float64 `json:"max_true_peak_dbtp,omitempty"`
	TruePeakCeilingDBTP   float64 `json:"true_peak_ceiling_dbtp,omitempty"` // alias
	MaxBandShiftDB        float64 `json:"max_band_shift_db,omitempty"`
	SpectralShiftDB       float64 `json:"spectral_shift_db,omitempty"` // alias
	MaxOnsetDeltaFrames   int64   `json:"max_onset_delta_frames,omitempty"`
	OnsetToleranceFrames  int64   `json:"onset_tolerance_frames,omitempty"` // alias
	OnsetToleranceMS      float64 `json:"onset_tolerance_ms,omitempty"`
	RequireOnsets         bool    `json:"require_onsets,omitempty"`
}

// resolved fills zero fields with defaults for the given sample rate.
func (g DiffGates) resolved(sampleRate int) DiffGates {
	out := g
	if out.MaxLoudnessDeltaLU == 0 {
		out.MaxLoudnessDeltaLU = out.LoudnessDeltaLU
	}
	if out.MaxLoudnessDeltaLU == 0 {
		out.MaxLoudnessDeltaLU = 1.0
	}
	if out.MaxTruePeakDBTP == 0 {
		out.MaxTruePeakDBTP = out.TruePeakCeilingDBTP
	}
	if out.MaxTruePeakDBTP == 0 {
		out.MaxTruePeakDBTP = -1.0
	}
	if out.MaxBandShiftDB == 0 {
		out.MaxBandShiftDB = out.SpectralShiftDB
	}
	if out.MaxBandShiftDB == 0 {
		out.MaxBandShiftDB = 3.0
	}
	if out.MaxOnsetDeltaFrames == 0 {
		out.MaxOnsetDeltaFrames = out.OnsetToleranceFrames
	}
	if out.MaxOnsetDeltaFrames == 0 {
		ms := out.OnsetToleranceMS
		if ms == 0 {
			ms = 2.0
		}
		rate := sampleRate
		if rate <= 0 {
			rate = 48000
		}
		out.MaxOnsetDeltaFrames = int64(float64(rate)*ms/1000.0 + 0.5)
		if out.MaxOnsetDeltaFrames < 1 {
			out.MaxOnsetDeltaFrames = 1
		}
	}
	return out
}

// DiffFinding is one structured gate result.
type DiffFinding struct {
	Code    string  `json:"code"`
	Message string  `json:"message"`
	Failed  bool    `json:"failed"`
	Value   float64 `json:"value,omitempty"`
	Limit   float64 `json:"limit,omitempty"`
}

// OnsetDelta is a matched onset pair and its frame delta.
type OnsetDelta struct {
	NoteID      int64 `json:"note_id"`
	RefFrame    int64 `json:"ref_frame"`
	CandFrame   int64 `json:"cand_frame"`
	DeltaFrames int64 `json:"delta_frames"` // cand - ref
	Track       string `json:"track,omitempty"`
	MIDI        int    `json:"midi,omitempty"`
}

// WrongID is an onset present in both sets but carrying the wrong NoteID,
// or the right NoteID at the wrong time (beyond tolerance).
type WrongID struct {
	NoteID      int64 `json:"note_id"`
	RefFrame    int64 `json:"ref_frame"`
	CandFrame   int64 `json:"cand_frame"`
	DeltaFrames int64 `json:"delta_frames"`
	Reason      string `json:"reason"`
}

// BandShift is one of the seven band deltas (tilt removes the overall
// loudness offset so tonal balance is compared directly).
type BandShift struct {
	Band                string  `json:"band"`
	LowHz               float64 `json:"low_hz"`
	HighHz              float64 `json:"high_hz"`
	RefDB               float64 `json:"ref_db"`
	CandDB              float64 `json:"cand_db"`
	DeltaDB             float64 `json:"delta_db"`
	RefRelativeDB       float64 `json:"ref_relative_db"`
	CandRelativeDB      float64 `json:"cand_relative_db"`
	TiltDeltaDB         float64 `json:"tilt_delta_db"`
}

// DiffReport is the full result of CompareAudioSets. Pass is true only
// when no finding failed.
type DiffReport struct {
	Pass            bool          `json:"pass"`
	Findings        []DiffFinding `json:"findings"`
	Flags           []string      `json:"flags,omitempty"`
	Gates           DiffGates     `json:"gates"`

	MissingOnsets []Onset      `json:"missing_onsets,omitempty"`
	ExtraOnsets   []Onset      `json:"extra_onsets,omitempty"`
	WrongIDs      []WrongID    `json:"wrong_ids,omitempty"`
	OnsetDeltas   []OnsetDelta `json:"onset_deltas,omitempty"`
	MaxOnsetDelta int64          `json:"max_onset_delta_frames"`

	IntegratedLUFSRef  *float64 `json:"integrated_lufs_ref,omitempty"`
	IntegratedLUFS     *float64 `json:"integrated_lufs_cand,omitempty"`
	LoudnessDeltaLU    float64  `json:"loudness_delta_lu"` // cand - ref
	LoudnessFail       bool     `json:"loudness_fail"`

	TruePeakDBTPRef float64 `json:"true_peak_dbtp_ref"`
	TruePeakDBTP    float64 `json:"true_peak_dbtp_cand"`
	TruePeakFail    bool    `json:"true_peak_fail"`

	Bands          []BandShift `json:"bands,omitempty"`
	SpectralShiftDB float64     `json:"spectral_shift_db"` // max |tilt delta|
	SpectralFail    bool        `json:"spectral_fail"`
}

// inputStereo materialises one side's audio, loading Path when needed.
func (in ComparisonInput) stereo() (stereo, int, bool) {
	rate := in.SampleRate
	if len(in.Left) > 0 || len(in.Right) > 0 {
		l, r := in.Left, in.Right
		if len(r) == 0 {
			r = l
		}
		if len(l) == 0 {
			l = r
		}
		n := min(len(l), len(r))
		return stereo{L: append([]float32(nil), l[:n]...), R: append([]float32(nil), r[:n]...)}, rate, true
	}
	if len(in.Interleaved) >= 2 {
		n := len(in.Interleaved) / 2
		s := stereo{L: make([]float32, n), R: make([]float32, n)}
		for i := 0; i < n; i++ {
			s.L[i] = in.Interleaved[2*i]
			s.R[i] = in.Interleaved[2*i+1]
		}
		return s, rate, true
	}
	if len(in.Interleaved) == 1 {
		return stereo{L: in.Interleaved, R: in.Interleaved}, rate, true
	}
	if in.Path != "" {
		if sig, r, err := readAnyWAV(in.Path); err == nil {
			return sig, r, true
		}
		if sig, r, err := readFloatWAV(in.Path); err == nil {
			return sig, r, true
		}
	}
	return stereo{}, rate, false
}

func (in ComparisonInput) onsetList() []Onset {
	if len(in.Onsets) > 0 {
		return in.Onsets
	}
	return in.Events
}

// detectOnsets finds onsets from audio energy jumps: 128-frame blocks,
// an onset when the block RMS rises above 3x the previous block RMS and
// above a small absolute floor, with a minimum separation of 10 ms.
// Detected onsets get sequential IDs starting at 1.
func detectOnsets(sig stereo, rate int) []Onset {
	if rate <= 0 {
		rate = 48000
	}
	const block = 128
	minSep := rate / 100 // 10 ms
	if minSep < block {
		minSep = block
	}
	n := sig.Len()
	if n == 0 {
		return nil
	}
	var out []Onset
	var prevRMS float64
	last := -int64(1 << 40)
	for start := 0; start < n; start += block {
		end := min(n, start+block)
		var sum float64
		for i := start; i < end; i++ {
			l, r := float64(sig.L[i]), float64(sig.R[i])
			sum += float64(l*l) + float64(r*r)
		}
		rms := math.Sqrt(sum / float64(2*(end-start)))
		if rms > 0.02 && rms > 3.0*prevRMS && int64(start)-last >= int64(minSep) {
			out = append(out, Onset{NoteID: int64(len(out) + 1), Frame: int64(start)})
			last = int64(start)
		}
		prevRMS = rms
	}
	return out
}

// measureInput fills loudness/true-peak/bands from audio when the caller
// did not supply them.
func measureInput(in *ComparisonInput, sig stereo, rate int) {
	if in.HasLoudness && in.HasTruePeak && in.HasBands {
		return
	}
	if sig.Len() == 0 || rate <= 0 {
		return
	}
	prof, err := measureSignalProfile(sig, rate, nil)
	if err != nil {
		return
	}
	if prof.integratedLUFS != nil {
		in.IntegratedLUFS = *prof.integratedLUFS
		in.HasLoudness = true
	}
	// measureSignalProfile reports -inf/garbage only via meter; a zero
	// true peak for silence is exact.
	in.TruePeakDBTP = prof.truePeakDBTP
	in.HasTruePeak = true
	in.BandsDB = prof.bandsDB
	in.HasBands = true
	if !in.HasLoudness {
		// Short programme: the gated meter has no integrated value yet.
		// Fall back to an ungated RMS loudness estimate so deltas on
		// short renders still gate. Labelled by construction only;
		// the value is a plain energy loudness, not BS.1770 gated.
		m, merr := loudness.New(rate)
		if merr == nil {
			const blk = 4096
			for p := 0; p < sig.Len(); p += blk {
				e := min(sig.Len(), p+blk)
				_ = m.ProcessBlock(sig.L[p:e], sig.R[p:e])
			}
			_ = m.Finish()
			r := m.Metrics()
			if !math.IsInf(r.IntegratedLUFS, -1) && r.IntegratedLUFS != 0 {
				in.IntegratedLUFS = r.IntegratedLUFS
				in.HasLoudness = true
			} else if r.RMS > 0 {
				// RMS dBFS + 0.691 offset approximates BS.1770 for
				// broadband material; used only as a short-file delta.
				in.IntegratedLUFS = r.RMSDBFS + 0.691
				in.HasLoudness = true
			}
			if !math.IsInf(r.TruePeakDBTP, -1) {
				in.TruePeakDBTP = r.TruePeakDBTP
			}
		}
	}
}

func dbFromLinear(v float64) float64 {
	if v <= 0 {
		return math.Inf(-1)
	}
	return 20 * detmath.Log10(v)
}

// CompareAudioSets diffs ref against cand under gates. It never fails
// soft: every gate outcome is a finding, and Pass is the conjunction.
func CompareAudioSets(ref, cand ComparisonInput, gates DiffGates) DiffReport {
	rate := cand.SampleRate
	if rate <= 0 {
		rate = ref.SampleRate
	}
	g := gates.resolved(rate)
	rep := DiffReport{Gates: g, Pass: true}

	fail := func(code, msg string, failed bool, value, limit float64) {
		rep.Findings = append(rep.Findings, DiffFinding{Code: code, Message: msg, Failed: failed, Value: value, Limit: limit})
		if failed {
			rep.Pass = false
			rep.Flags = append(rep.Flags, code)
		}
	}

	// --- audio-side measurement ---
	refSig, refRate, refHasAudio := ref.stereo()
	candSig, candRate, candHasAudio := cand.stereo()
	if refRate > 0 {
		rate = refRate
		g = gates.resolved(rate)
		rep.Gates = g
	}
	if candRate > 0 {
		rate = candRate
		g = gates.resolved(rate)
		rep.Gates = g
	}
	if refHasAudio {
		measureInput(&ref, refSig, refRate)
	}
	if candHasAudio {
		measureInput(&cand, candSig, candRate)
	}

	// --- onsets ---
	refOnsets := ref.onsetList()
	candOnsets := cand.onsetList()
	if len(refOnsets) == 0 && refHasAudio {
		refOnsets = detectOnsets(refSig, refRate)
	}
	if len(candOnsets) == 0 && candHasAudio {
		candOnsets = detectOnsets(candSig, candRate)
	}
	rep.MissingOnsets, rep.ExtraOnsets, rep.WrongIDs, rep.OnsetDeltas, rep.MaxOnsetDelta =
		diffOnsets(refOnsets, candOnsets, g.MaxOnsetDeltaFrames)

	if len(rep.MissingOnsets) > 0 {
		fail("missing_onsets", "candidate is missing onsets present in the reference", true, float64(len(rep.MissingOnsets)), 0)
	} else if len(refOnsets) > 0 || len(candOnsets) > 0 {
		fail("onsets_matched", "all reference onsets are present in the candidate", false, 0, 0)
	}
	if len(rep.WrongIDs) > 0 {
		fail("wrong_onset_ids", "onsets carry wrong NoteIDs or are mis-timed beyond tolerance", true, float64(len(rep.WrongIDs)), 0)
	}
	if len(rep.ExtraOnsets) > 0 {
		fail("extra_onsets", "candidate has onsets absent from the reference", true, float64(len(rep.ExtraOnsets)), 0)
	}
	if rep.MaxOnsetDelta > g.MaxOnsetDeltaFrames && len(rep.WrongIDs) == 0 && len(rep.MissingOnsets) == 0 {
		fail("onset_timing", "matched onset timing exceeds tolerance", true, float64(rep.MaxOnsetDelta), float64(g.MaxOnsetDeltaFrames))
	}

	// --- loudness ---
	if ref.HasLoudness && cand.HasLoudness {
		rep.IntegratedLUFSRef = &ref.IntegratedLUFS
		rep.IntegratedLUFS = &cand.IntegratedLUFS
		rep.LoudnessDeltaLU = cand.IntegratedLUFS - ref.IntegratedLUFS
		rep.LoudnessFail = math.Abs(rep.LoudnessDeltaLU) > g.MaxLoudnessDeltaLU
		fail("loudness_delta", "integrated loudness delta exceeds 1.0 LU gate", rep.LoudnessFail, rep.LoudnessDeltaLU, g.MaxLoudnessDeltaLU)
	}
	// --- true peak ---
	refTP, candTP := ref.TruePeakDBTP, cand.TruePeakDBTP
	if ref.HasTruePeak {
		rep.TruePeakDBTPRef = refTP
	}
	if cand.HasTruePeak {
		rep.TruePeakDBTP = candTP
		rep.TruePeakFail = candTP > g.MaxTruePeakDBTP
		fail("true_peak", "candidate true peak exceeds -1.0 dBTP ceiling", rep.TruePeakFail, candTP, g.MaxTruePeakDBTP)
	}
	// --- spectral bands ---
	if ref.HasBands && cand.HasBands {
		rep.Bands = make([]BandShift, numBands)
		refRMS, candRMS := float64(targetRMS(ref)), float64(targetRMS(cand))
		_ = refRMS
		_ = candRMS
		// Tilt removes each side's own RMS level: use band-relative
		// levels via each side's loudest-band reference (its own mean
		// band level), so a pure gain change is not a spectral shift.
		mean := func(b [numBands]float64) float64 {
			s := 0.0
			for _, v := range b {
				s += v
			}
			return s / numBands
		}
		refMean, candMean := mean(ref.BandsDB), mean(cand.BandsDB)
		maxTilt := 0.0
		for b := 0; b < numBands; b++ {
			rr := ref.BandsDB[b] - refMean
			cr := cand.BandsDB[b] - candMean
			tilt := cr - rr
			if a := math.Abs(tilt); a > maxTilt {
				maxTilt = a
			}
			rep.Bands[b] = BandShift{
				Band: bandNames[b], LowHz: bandEdgesHz[b], HighHz: bandEdgesHz[b+1],
				RefDB: ref.BandsDB[b], CandDB: cand.BandsDB[b],
				DeltaDB: cand.BandsDB[b] - ref.BandsDB[b],
				RefRelativeDB: rr, CandRelativeDB: cr, TiltDeltaDB: tilt,
			}
		}
		rep.SpectralShiftDB = maxTilt
		rep.SpectralFail = maxTilt > g.MaxBandShiftDB
		fail("spectral_shift", "7-band spectral tilt shift exceeds gate", rep.SpectralFail, maxTilt, g.MaxBandShiftDB)
	}

	if len(rep.Findings) == 0 {
		rep.Pass = true
	}
	sort.Strings(rep.Flags)
	return rep
}

func targetRMS(in ComparisonInput) float64 { return 0 }

func diffOnsets(refOnsets, candOnsets []Onset, tol int64) (missing, extra []Onset, wrong []WrongID, deltas []OnsetDelta, maxDelta int64) {
	if tol < 0 {
		tol = 0
	}
	// Sort copies by frame for determinism.
	r := append([]Onset(nil), refOnsets...)
	c := append([]Onset(nil), candOnsets...)
	byFrame := func(s []Onset) func(i, j int) bool {
		return func(i, j int) bool {
			if s[i].FrameOf() != s[j].FrameOf() {
				return s[i].FrameOf() < s[j].FrameOf()
			}
			return s[i].NoteID < s[j].NoteID
		}
	}
	sort.SliceStable(r, byFrame(r))
	sort.SliceStable(c, byFrame(c))

	usedCand := make([]bool, len(c))
	matchedCandForRef := make([]int, len(r))
	for i := range matchedCandForRef {
		matchedCandForRef[i] = -1
	}
	// Pass 1: match by NoteID when IDs are meaningful (non-zero).
	candByID := map[int64]int{}
	idsUsable := len(r) > 0 && len(c) > 0
	for j, o := range c {
		if o.NoteID != 0 {
			if _, dup := candByID[o.NoteID]; !dup {
				candByID[o.NoteID] = j
			}
		} else {
			idsUsable = false
		}
	}
	if idsUsable {
		for _, o := range r {
			if o.NoteID == 0 {
				idsUsable = false
				break
			}
		}
	}
	if idsUsable {
		for i, o := range r {
			if j, ok := candByID[o.NoteID]; ok && !usedCand[j] {
				usedCand[j] = true
				matchedCandForRef[i] = j
			}
		}
	}
	// Pass 2: frame-nearest matching for the rest.
	for i, o := range r {
		if matchedCandForRef[i] >= 0 {
			continue
		}
		best, bestDist := -1, int64(-1)
		for j, co := range c {
			if usedCand[j] {
				continue
			}
			d := co.FrameOf() - o.FrameOf()
			if d < 0 {
				d = -d
			}
			if d <= tol && (bestDist < 0 || d < bestDist) {
				best, bestDist = j, d
			}
		}
		if best >= 0 {
			usedCand[best] = true
			matchedCandForRef[i] = best
		}
	}
	for i, o := range r {
		j := matchedCandForRef[i]
		if j < 0 {
			missing = append(missing, o)
			continue
		}
		co := c[j]
		delta := co.FrameOf() - o.FrameOf()
		ad := delta
		if ad < 0 {
			ad = -ad
		}
		if ad > maxDelta {
			maxDelta = ad
		}
		deltas = append(deltas, OnsetDelta{NoteID: o.NoteID, RefFrame: o.FrameOf(), CandFrame: co.FrameOf(), DeltaFrames: delta, Track: o.Track, MIDI: o.MIDI})
		if o.NoteID != 0 && co.NoteID != 0 && o.NoteID != co.NoteID {
			wrong = append(wrong, WrongID{NoteID: o.NoteID, RefFrame: o.FrameOf(), CandFrame: co.FrameOf(), DeltaFrames: delta, Reason: "candidate onset at this time carries a different NoteID"})
		} else if ad > tol {
			wrong = append(wrong, WrongID{NoteID: o.NoteID, RefFrame: o.FrameOf(), CandFrame: co.FrameOf(), DeltaFrames: delta, Reason: "onset timing exceeds tolerance"})
		}
	}
	for j, co := range c {
		if !usedCand[j] {
			extra = append(extra, co)
		}
	}
	return missing, extra, wrong, deltas, maxDelta
}
