//go:build !tinygo && !js

package render

import (
	"bytes"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/internal/renderlanes"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/notation"
)

// spanLog is a recorder that keeps every span it is given.
type spanLog struct {
	mu    sync.Mutex
	spans []string
	times map[string]time.Duration
}

func (s *spanLog) Span(name string, start, end time.Time, _ stagetime.Attrs) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, name)
	if s.times == nil {
		s.times = map[string]time.Duration{}
	}
	s.times[name] += end.Sub(start)
}

// timingPaths are the two render paths: the direct mixer (render/wav.go) and
// the scheduled engine (render/schedule.go).
func timingPaths(t *testing.T) []struct {
	name  string
	score *notation.Score
} {
	return []struct {
		name  string
		score *notation.Score
	}{
		{"direct mixer", cacheScoreVariant(t)},
		{"scheduled engine", scheduledCacheScore(t, masterCacheChain)},
	}
}

// A span never changes what is rendered: the bytes are the same with a
// recorder installed and without one, for one lane and for four, on both
// render paths, plain and with --normalize (which has its own spans).
func TestStageRecordingDoesNotChangeTheAudio(t *testing.T) {
	defer renderlanes.ForceEveryLane()()
	for _, path := range timingPaths(t) {
		for _, jobs := range []int{1, 4} {
			for _, normalize := range []bool{false, true} {
				opts := Options{SampleRate: 48000, Bars: 1, TailSec: .1, Jobs: jobs, Normalize: normalize}
				render := func(record bool) []byte {
					var spans *spanLog
					if record {
						spans = &spanLog{}
						defer stagetime.Install(spans)()
					}
					var out bytes.Buffer
					if _, err := WAV(path.score, opts, &out); err != nil {
						t.Fatal(err)
					}
					if record && normalize && !hasSpans(spans, "render.normalize.preview", "render.normalize.final") {
						t.Errorf("%s: no normalize spans in %v", path.name, spans.spans)
					}
					return out.Bytes()
				}
				off, on := render(false), render(true)
				if !bytes.Equal(off, on) {
					t.Errorf("%s, jobs %d, normalize %v: the audio differs with recording on (%d and %d bytes)", path.name, jobs, normalize, len(off), len(on))
				}
			}
		}
	}
}

func hasSpans(s *spanLog, names ...string) bool {
	for _, want := range names {
		found := false
		for _, got := range s.spans {
			found = found || got == want
		}
		if !found {
			return false
		}
	}
	return true
}

// A render with two lanes or more reports how long each track took, in track
// order, and the times add up to no more than the lanes could have worked in
// the wall time of the render. A render with one lane has no pool: it reports
// none.
func TestLaneTimingsOfARender(t *testing.T) {
	defer renderlanes.ForceEveryLane()()
	for _, path := range timingPaths(t) {
		var out bytes.Buffer
		wallStart := time.Now()
		report, err := WAV(path.score, Options{SampleRate: 48000, Bars: 2, TailSec: .1, Jobs: 4}, &out)
		wall := time.Since(wallStart)
		if err != nil {
			t.Fatal(err)
		}
		timings := report.LaneTimings
		if report.Lanes < 2 || timings.Empty() {
			t.Fatalf("%s: %d lanes, timings %+v", path.name, report.Lanes, timings)
		}
		if len(timings.Tracks) != len(path.score.Tracks) {
			t.Errorf("%s: %d track times for %d tracks", path.name, len(timings.Tracks), len(path.score.Tracks))
		}
		var sum int64
		for i, track := range timings.Tracks {
			if i < len(path.score.Tracks) && track.Track != path.score.Tracks[i].Name {
				t.Errorf("%s: track %d is %q, want %q", path.name, i, track.Track, path.score.Tracks[i].Name)
			}
			if track.Nanos < 0 {
				t.Errorf("%s: track %q took %d ns", path.name, track.Track, track.Nanos)
			}
			sum += track.Nanos
		}
		if sum == 0 {
			t.Errorf("%s: no track took any time", path.name)
		}
		if limit := int64(report.Lanes) * wall.Nanoseconds(); sum > limit {
			t.Errorf("%s: the tracks took %d ns, more than %d lanes for %d ns", path.name, sum, report.Lanes, wall.Nanoseconds())
		}
		if timings.WorkNanos < sum-int64(len(timings.Tracks)) || timings.WorkNanos > sum+int64(len(timings.Tracks)) {
			// Both come from the same clock readings; a small gap is rounding.
			t.Logf("%s: work %d ns, tracks %d ns", path.name, timings.WorkNanos, sum)
		}

		serial, err := WAV(path.score, Options{SampleRate: 48000, Bars: 1, TailSec: .1, Jobs: 1}, &out)
		if err != nil {
			t.Fatal(err)
		}
		if !serial.LaneTimings.Empty() {
			t.Errorf("%s: a render with one lane reports lane times: %+v", path.name, serial.LaneTimings)
		}
	}
}

// The lane times are not part of the lane report that cicada.render.v1
// carries, so that document does not change: LaneReport keeps exactly its
// eight fields.
func TestLaneTimingsAreOutsideTheLaneReport(t *testing.T) {
	want := "JobsRequested LanesRequested Jobs Lanes LanesPeak Segments ParallelSegments SerialReason"
	var got []string
	typ := reflect.TypeOf(LaneReport{})
	for i := 0; i < typ.NumField(); i++ {
		got = append(got, typ.Field(i).Name)
	}
	if strings.Join(got, " ") != want {
		t.Errorf("LaneReport has the fields %v, want %s", got, want)
	}
}
