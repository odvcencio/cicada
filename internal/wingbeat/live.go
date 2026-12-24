//go:build !tinygo && !js

package wingbeat

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

// Played draws the voices that reached the engine, even when a session
// slot replaces the arrangement at the same tick.
func Played(p liveplay.Performance) Frame {
	f := Frame{Tick: p.Tick, Bar: p.Bar, Beat: p.Beat, Live: true, Plugins: p.Plugins, PluginChanges: p.Changes,
		Level: p.Level, Brightness: p.Brightness, Movement: p.Movement, Voices: []string{},
		phase: float64(p.Tick) * tau / float64(16*seq.PPQ), pulse: detmath.Exp(-5.5 * float64(p.BeatOffset) / float64(max(1, p.BeatTicks))),
		bass: .48 * float64(p.Level), shimmer: float64(p.Brightness)}
	notes := p.Notes[:p.Count]
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Pitch < notes[j].Pitch })
	for _, n := range notes {
		f.Voices = append(f.Voices, pitch(n.Pitch))
		strength := float64(n.Velocity) / 110
		if n.Pitch < 49 {
			f.bass = max(f.bass, strength*(.32+float64(.68*detmath.Exp(-2*float64(n.Age)))))
			if notes[len(notes)-1].Pitch >= 49 {
				continue
			}
		}
		if len(f.wings) < 6 {
			f.wings = append(f.wings, voice{float64(n.Pitch), math.Sqrt(strength)})
		}
	}
	for lane, n := range p.Drums {
		if n.Strength > 0 && n.Age < 1.6 {
			f.hits = append(f.hits, hit{float64(n.Age), float64(n.Strength), drum.MIDINotes[lane]})
			f.shimmer = max(f.shimmer, float64(n.Strength)*detmath.Exp(-6*float64(n.Age)))
		}
	}
	return f.withWings()
}

// Stage lives across player restarts. Preview may skip a busy frame.
// A recording must keep every sample or refuse publication.
type Stage struct {
	mu     sync.Mutex
	latest liveplay.Performance
	take   atomic.Pointer[Take]
}

func (s *Stage) SetMix(m Mix) {
	if t := s.take.Load(); t != nil {
		t.mix.Store(&m)
	}
}
func (s *Stage) Reset() {
	s.mu.Lock()
	s.latest = liveplay.Performance{}
	s.mu.Unlock()
}
func (s *Stage) Latest() liveplay.Performance {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest
}

type picture struct {
	state liveplay.Performance
	mix   Mix
}
type block struct {
	picture
	input       inputBlock
	n           int
	left, right [256]float32
}

// Observe must never wait for a viewer, a disk write or the movie encoder.
func (s *Stage) Observe(p liveplay.Performance, l, r []float32) {
	s.ObserveInput(p, l, r, capture.Block{}, 0, nil, 0)
}

func (s *Stage) preview(p liveplay.Performance) {
	if s.mu.TryLock() {
		s.latest = p
		s.mu.Unlock()
	}
}

// ObserveInput borrows the current native period. start identifies this
// player block inside the period, including a possible partial count-in.
func (s *Stage) ObserveInput(p liveplay.Performance, l, r []float32, clock capture.Block, session uint64, input [][]float32, start int) {
	t := s.take.Load()
	if t == nil || !t.gate.TryRLock() {
		s.preview(p)
		return
	}
	defer t.gate.RUnlock()
	if s.take.Load() != t {
		return
	}
	var b block
	if len(l) > len(b.left) || len(l) != len(r) {
		t.overrun.Store(true)
		return
	}
	b.state, b.mix, b.n = p, *t.mix.Load(), len(l)
	if w := t.input; w != nil {
		select {
		case b.input.samples = <-w.free:
		default:
			t.overrun.Store(true)
			return
		}
		peak := b.selectInput(w, clock, session, input, start)
		if peak >= 0 && peak <= math.MaxFloat32 {
			w.peak.Store(math.Float32bits(peak))
			p.Level = max(p.Level, min(1, peak*2))
		} else {
			b.input.valid = false
		}
	}
	s.preview(p)
	copy(b.left[:], l)
	copy(b.right[:], r)
	select {
	case t.q <- b:
	default:
		t.overrun.Store(true)
	}
}

type Take struct {
	input    *inputWriter
	stage    *Stage
	mix      atomic.Pointer[Mix]
	gate     sync.RWMutex
	q        chan block
	done     chan struct{}
	audio    *os.File
	journal  *journal
	saved    atomic.Int64
	samples  atomic.Int64
	rate     atomic.Int64
	overrun  atomic.Bool
	pictures []picture
	err      error
}

func (s *Stage) Record(m Mix) (*Take, error) {
	return s.RecordInput(m, nil)
}

func (s *Stage) RecordInput(m Mix, input *InputMix) (*Take, error) {
	return s.RecordSession(m, input, "", "", false)
}

// RecordSession journals live sets in a private workspace. An empty directory
// keeps the ephemeral in-process API used by non-Studio clients.
func (s *Stage) RecordSession(m Mix, input *InputMix, dir, revision string, tracks bool) (*Take, error) {
	if input != nil {
		if input.Source == "routed" && !tracks {
			return nil, fmt.Errorf("routed inputs require multitrack recording")
		}
		frozen := *input
		frozen.Routes = slices.Clone(input.Routes)
		input = &frozen
		if err := input.Validate(); err != nil {
			return nil, err
		}
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	var f *os.File
	var err error
	var j *journal
	if dir != "" {
		j, err = startJournal(dir, revision, m, input, tracks)
		if err == nil {
			f = j.file
		}
	} else if tracks {
		return nil, fmt.Errorf("multitrack sessions need recovery storage")
	} else {
		f, err = os.CreateTemp("", "cicada-wingbeat-*.pcm")
	}
	if err != nil {
		return nil, err
	}
	// Cap preallocated capture storage at 16 MiB of selected input.
	slots := 1024
	if input != nil {
		slots = min(slots, 16384/input.width())
	}
	t := &Take{journal: j, stage: s, q: make(chan block, slots), done: make(chan struct{}), audio: f}
	if input != nil {
		t.input = newInputWriter(*input, tracks, slots+1)
	}
	t.mix.Store(&m)
	if !s.take.CompareAndSwap(nil, t) {
		if j != nil {
			j.close(true)
		} else {
			f.Close()
			os.Remove(f.Name())
		}
		return nil, fmt.Errorf("Wingbeat is already recording")
	}
	go t.spool()
	return t, nil
}

// Stop cuts the take at a block boundary. Wait for any in-flight copy
// before closing the channel, never for the disk.
func (t *Take) Stop() {
	t.gate.Lock()
	defer t.gate.Unlock()
	if t.stage != nil && t.stage.take.CompareAndSwap(t, nil) {
		close(t.q)
	}
}

func (t *Take) Close() { _ = t.Release(false) }

// Release keeps an interrupted or failed export for another attempt.
func (t *Take) Release(keep bool) error {
	t.Stop()
	<-t.done
	if t.journal != nil {
		return t.journal.close(!keep || t.samples.Load() == 0 && t.saved.Load() == 0)
	}
	t.audio.Close()
	return os.Remove(t.audio.Name())
}

func (t *Take) Progress() (Progress, int64) {
	samples, rate := t.samples.Load(), t.rate.Load()
	step := max(1, rate/FPS)
	n := int((samples + step - 1) / step)
	return Progress{Frames: n, Samples: samples}, rate
}

func (t *Take) Done() <-chan struct{} { return t.done }

func (t *Take) spool() {
	defer close(t.done)
	stride := 8
	if t.input != nil {
		stride = t.input.stride()
	}
	pcm := make([]byte, 256*stride)
	var dst io.Writer = t.audio
	if t.journal != nil {
		dst = &t.journal.buffer
	}
	var samples, rate, pictures int64
	for b := range t.q {
		if t.overrun.Load() {
			break
		}
		if rate == 0 {
			rate = int64(b.state.Rate)
			t.rate.Store(rate)
		}
		if rate < FPS || rate%FPS != 0 || rate != int64(b.state.Rate) {
			t.err = fmt.Errorf("Wingbeat needs one sample rate divisible by %d throughout the set (started at %d Hz, received %d Hz)", FPS, rate, b.state.Rate)
			return
		}
		end := samples + int64(b.n)
		if end > math.MaxUint32 {
			t.err = fmt.Errorf("Wingbeat set exceeds the movie duration limit")
			return
		}
		for pictures*(rate/FPS) < end {
			pictures++
			t.pictures = append(t.pictures, b.picture)
		}
		if t.input != nil {
			t.err = t.input.write(dst, &b, pcm)
			t.input.free <- b.input.samples
		} else {
			for i := 0; i < b.n; i++ {
				if t.err = writeSample(pcm[8*i:], stereo{b.left[i], b.right[i]}); t.err != nil {
					return
				}
			}
			_, t.err = dst.Write(pcm[:b.n*8])
		}
		if t.err != nil {
			return
		}
		samples = end
		t.samples.Store(samples)
		if t.err = t.checkpoint(false); t.err != nil {
			return
		}
	}
	if t.overrun.Load() {
		t.err = fmt.Errorf("Wingbeat recording overran the audio queue, no movie was published")
	} else if t.input != nil {
		t.err = t.input.flush(dst, pcm[:])
	}
	if t.err == nil {
		t.err = t.checkpoint(true)
	}
}

// Movie reads the actual stereo output, never replays a plugin or score.
func (t *Take) Movie(ctx context.Context, dst io.WriteSeeker, update func(Progress)) error {
	t.Stop()
	<-t.done
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.err != nil {
		return t.err
	}
	samples, rate := t.samples.Load(), t.rate.Load()
	if samples == 0 {
		return fmt.Errorf("no playback captured, start transport before finishing the set")
	}
	if t.journal != nil {
		r := t.journal.reader()
		return muxMovie(ctx, dst, r, samples, rate, true, r.picture, update)
	}
	return muxMovie(ctx, dst, io.NewSectionReader(t.audio, 0, samples*8), samples, rate, true, func(start int64) (Frame, Mix) {
		p := t.pictures[start/(rate/FPS)]
		frame := Played(p.state)
		frame.input = t.input != nil
		return frame, p.mix
	}, update)
}
