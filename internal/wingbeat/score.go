// Package wingbeat draws scored and performed music. Only the bounded
// performance handoff runs on the audio thread.
package wingbeat

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/smf"
)

const Rate = 48000

type Score struct {
	Tracks []string `json:"tracks"`
	Title  string   `json:"title"`
	End    int64    `json:"end_tick"`
	Notes  int      `json:"notes"`
	tempo  *project.TempoMap
	meter  seq.MeterMap
	parts  []part
}

type part struct {
	name  string
	notes []smf.Note
}

func Compile(p *project.Project) (*Score, error) {
	tracks, err := smf.NoteTimeline(p)
	if err != nil {
		return nil, err
	}
	meter := p.MeterMap()
	tempo, err := project.NewTempoMap(meter, Rate, int64(p.TempoMilli), project.SongTempoChanges(p))
	if err != nil {
		return nil, err
	}
	s := &Score{Title: p.Title, tempo: tempo, meter: meter}
	solo := slices.ContainsFunc(p.Tracks, func(t project.Track) bool { return t.Mixer.Solo })
	for i, t := range tracks {
		s.Tracks = append(s.Tracks, t.Name)
		s.End = max(s.End, t.EndTick)
		m := p.Tracks[i].Mixer
		if m.Mute || solo && !m.Solo {
			continue
		}
		slices.SortStableFunc(t.Notes, func(a, b smf.Note) int { return int(a.Tick - b.Tick) })
		s.parts = append(s.parts, part{t.Name, t.Notes})
		s.Notes += len(t.Notes)
	}
	if s.End <= 0 {
		return nil, fmt.Errorf("Wingbeat needs a song with a duration")
	}
	return s, nil
}

type Mix struct {
	A        string  `json:"preset_a"`
	B        string  `json:"preset_b"`
	Position float64 `json:"position"`
}

func DefaultMix() Mix { return Mix{"Iris", "Ember", 0} }

func (m Mix) Validate() error {
	if _, ok := styles[m.A]; !ok {
		return fmt.Errorf("unknown Wingbeat preset %q", m.A)
	}
	if _, ok := styles[m.B]; !ok {
		return fmt.Errorf("unknown Wingbeat preset %q", m.B)
	}
	if !(m.Position >= 0 && m.Position <= 1) {
		return fmt.Errorf("Wingbeat position must be between 0 and 1")
	}
	return nil
}

type Frame struct {
	input                       bool
	Tick                        int64    `json:"tick"`
	Bar                         int64    `json:"bar"`
	Beat                        int64    `json:"beat"`
	Voices                      []string `json:"voices"`
	Live                        bool     `json:"live,omitempty"`
	Plugins                     int      `json:"plugins,omitempty"`
	PluginChanges               uint64   `json:"plugin_changes,omitempty"`
	Level                       float32  `json:"level,omitempty"`
	Brightness                  float32  `json:"brightness,omitempty"`
	Movement                    float32  `json:"movement,omitempty"`
	phase, pulse, bass, shimmer float64
	wings                       []voice
	hits                        []hit
}

type voice struct{ pitch, strength float64 }
type hit struct {
	age, strength float64
	pitch         uint8
}

func pitch(n uint8) string {
	return fmt.Sprintf("%s%d", [...]string{"C", "C♯", "D", "D♯", "E", "F", "F♯", "G", "G♯", "A", "A♯", "B"}[n%12], int(n)/12-1)
}

// Frame is random access. Limit the work per track even in dense rolls.
// Percussion drives the rings, low notes the nucleus and the strongest
// pitched voices the ribbons. A beat remains visible on audio-only tracks.
func (s *Score) Frame(tick int64, stopped []string) Frame {
	bar, off := s.meter.BarAt(tick)
	unit := s.meter.BeatTicks(bar)
	f := Frame{Tick: tick, Bar: bar + 1, Beat: off/unit + 1, phase: float64(tick) * 2 * math.Pi / float64(16*seq.PPQ), pulse: detmath.Exp(-5.5 * float64(off%unit) / float64(unit)), Voices: []string{}}
	type key struct {
		note  smf.Note
		force float64
	}
	var keys []key
	for _, p := range s.parts {
		if slices.Contains(stopped, p.name) {
			continue
		}
		end := sort.Search(len(p.notes), func(i int) bool { return p.notes[i].Tick > tick })
		for i := end - 1; i >= max(0, end-32); i-- {
			n := p.notes[i]
			age := float64(tick-n.Tick) / float64(seq.PPQ)
			v := float64(n.Vel) / 110
			if n.Chan == 9 {
				if age > 1.6 {
					break
				}
				f.hits = append(f.hits, hit{age, v, n.Note})
				f.shimmer = max(f.shimmer, v*detmath.Exp(-age*6))
				continue
			}
			decay := detmath.Exp(-float64(max(0, tick-n.Tick-n.Dur)) / 390)
			if decay < .015 {
				continue
			}
			if n.Note < 49 {
				f.bass = max(f.bass, v*(float64(.32*decay)+float64(.68*detmath.Exp(-age*2))))
			}
			keys = append(keys, key{n, v * decay})
		}
	}
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].force > keys[j].force })
	if len(keys) > 6 {
		keys = keys[:6]
	}
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].note.Note < keys[j].note.Note })
	for _, k := range keys {
		n := k.note.Note
		if tick < k.note.Tick+k.note.Dur {
			f.Voices = append(f.Voices, pitch(n))
		}
		if n < 49 && len(keys) > 1 && keys[len(keys)-1].note.Note >= 49 {
			continue
		}
		f.wings = append(f.wings, voice{float64(n), min(1.2, math.Sqrt(k.force))})
	}
	return f.withWings()
}

func (f Frame) withWings() Frame {
	if len(f.wings) == 0 {
		f.wings = []voice{{55, .32 + float64(.3*f.pulse)}, {69, .35 + float64(.2*f.shimmer)}}
	}
	return f
}
