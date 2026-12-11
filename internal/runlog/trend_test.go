package runlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// trendBatch describes n runs of one binary: failed of them exit 1 with the
// error code, all with the same wall time.
type trendBatch struct {
	rev      string
	modified bool
	runs     int
	failed   int
	code     string
	wall     float64
	audio    float64 // result.audio_seconds when non-zero
}

func trendLog(batches ...trendBatch) *Log {
	log := &Log{}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	n := 0
	for _, b := range batches {
		for i := 0; i < b.runs; i++ {
			n++
			line := fixtureLine(fmt.Sprintf("%016x", n), at.Format(timeFormat), func(l *Line) {
				l.Command = "render"
				l.Binary = Binary{Version: "dev", Revision: b.rev, Modified: b.modified, SoundRevision: 2}
				l.WallMS = b.wall
				if b.audio > 0 {
					l.Result = map[string]any{"audio_seconds": b.audio}
				}
				if i < b.failed {
					l.Exit, l.ErrorCode = 1, b.code
				}
			})
			log.Entries = append(log.Entries, Entry{Line: line, At: at})
			at = at.Add(time.Hour)
		}
	}
	return log
}

// Both thresholds, on both sides, and the 20-run minimum.
func TestTrendMarks(t *testing.T) {
	cases := []struct {
		name       string
		prev, cur  trendBatch
		failedUp   bool
		medianUp   bool
		wantMarked bool
	}{
		{"share up exactly 10 points", trendBatch{runs: 20, failed: 2, wall: 100}, trendBatch{runs: 20, failed: 4, wall: 100}, true, false, true},
		{"share up 9.5 points", trendBatch{runs: 20, failed: 2, wall: 100}, trendBatch{runs: 20, failed: 3, wall: 100}, false, false, false},
		{"share up from 0 to 10 points", trendBatch{runs: 20, failed: 0, wall: 100}, trendBatch{runs: 20, failed: 2, wall: 100}, true, false, true},
		{"share down", trendBatch{runs: 20, failed: 8, wall: 100}, trendBatch{runs: 20, failed: 0, wall: 100}, false, false, false},
		{"share compared as fractions of different sizes", trendBatch{runs: 40, failed: 4, wall: 100}, trendBatch{runs: 20, failed: 4, wall: 100}, true, false, true},
		{"median up exactly 20 percent", trendBatch{runs: 20, wall: 100}, trendBatch{runs: 20, wall: 120}, false, true, true},
		{"median up 19 percent", trendBatch{runs: 20, wall: 100}, trendBatch{runs: 20, wall: 119}, false, false, false},
		{"median down", trendBatch{runs: 20, wall: 100}, trendBatch{runs: 20, wall: 50}, false, false, false},
		{"both", trendBatch{runs: 20, wall: 100}, trendBatch{runs: 20, failed: 5, wall: 200}, true, true, true},
		{"19 runs before", trendBatch{runs: 19, wall: 100}, trendBatch{runs: 20, failed: 20, wall: 900}, false, false, false},
		{"19 runs after", trendBatch{runs: 20, wall: 100}, trendBatch{runs: 19, failed: 19, wall: 900}, false, false, false},
		{"20 runs each", trendBatch{runs: 20, wall: 100}, trendBatch{runs: 20, failed: 20, wall: 900}, true, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.prev.rev, c.cur.rev = "aaaaaaaaaaaa", "bbbbbbbbbbbb"
			doc, err := Trend(trendLog(c.prev, c.cur), TrendQuery{})
			if err != nil || len(doc.Rows) != 2 {
				t.Fatalf("rows %d, %v", len(doc.Rows), err)
			}
			m := doc.Rows[1].Mark
			if (m != nil) != c.wantMarked {
				t.Fatalf("marked = %v, want %v (%+v)", m != nil, c.wantMarked, m)
			}
			if m != nil && (m.FailedUp != c.failedUp || m.MedianUp != c.medianUp) {
				t.Fatalf("mark %+v, want failed %v median %v", m, c.failedUp, c.medianUp)
			}
			if doc.Rows[0].Mark != nil {
				t.Fatal("the first row has nothing before it")
			}
		})
	}
}

func TestTrendByBinaryText(t *testing.T) {
	log := trendLog(
		trendBatch{rev: "3a4cfa79b210", runs: 20, failed: 1, code: "loudness_target_missed", wall: 100, audio: 5},
		trendBatch{rev: "db22d8eb07c4", runs: 20, failed: 1, code: "loudness_target_missed", wall: 130, audio: 5},
		trendBatch{rev: "58f19b05a1c2", modified: true, runs: 22, failed: 6, code: "render_failed", wall: 130},
	)
	// One crash in the last batch, and three slow runs there so its median
	// and its 90th percentile differ.
	log.Entries[len(log.Entries)-1].Line.ErrorCode = "internal_error"
	for i := 1; i <= 3; i++ {
		log.Entries[len(log.Entries)-i].Line.WallMS = 900
	}
	log.Skipped = 1
	doc, err := Trend(log, TrendQuery{Command: "render"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	RenderTrend(&buf, doc, utc)
	want := `render: 62 runs, 2026-12-01 to 2026-12-03, by binary revision in order of first use; 1 line skipped

  key            sound  runs  failed   most common error       median ms  p90 ms  ms per audio s
  3a4cfa79b210   2      20    1 (5%)   loudness_target_missed  100        100     20.0
  db22d8eb07c4   2      20    1 (5%)   loudness_target_missed  130        130     26.0            <- median up 30%
  58f19b05a1c2+  2      22    6 (27%)  render_failed           130        900                     <- failed up 22 points

1 crash (internal_error), the last on 58f19b05a1c2+: cicada log show 000000000000003e
`
	if buf.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestTrendByDayAndFilters(t *testing.T) {
	log := trendLog(trendBatch{rev: "aaaaaaaaaaaa", runs: 30, failed: 3, code: "x", wall: 10})
	doc, err := Trend(log, TrendQuery{By: ByDay, UTC: true})
	if err != nil {
		t.Fatal(err)
	}
	// 30 hourly runs from 09:00 on 1 December: 15 on the 1st, 15 on the 2nd.
	if len(doc.Rows) != 2 || doc.Rows[0].Key != "2026-12-01" || doc.Rows[0].Runs != 15 || doc.Rows[1].Runs != 15 {
		t.Fatalf("rows %+v", doc.Rows)
	}
	if _, err := Trend(log, TrendQuery{By: "week"}); err == nil {
		t.Fatal("an unknown --by must be a usage error")
	}
	if d, _ := Trend(log, TrendQuery{Command: "check"}); d.Runs != 0 || len(d.Rows) != 0 {
		t.Fatalf("command filter: %+v", d)
	}
	var buf bytes.Buffer
	RenderTrend(&buf, TrendDoc{Command: "render"}, utc)
	if buf.String() != "render: no runs\n" {
		t.Fatalf("empty: %q", buf.String())
	}
}

func TestPercentiles(t *testing.T) {
	if got := median([]float64{1, 2, 3, 4}); got != 2.5 {
		t.Fatalf("median %v", got)
	}
	ten := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if got := nearestRank(ten, 0.9); got != 9 {
		t.Fatalf("p90 of 1..10 = %v, want 9", got)
	}
	if got := nearestRank(append(ten, 11), 0.9); got != 10 {
		t.Fatalf("p90 of 1..11 = %v, want 10", got)
	}
}

// The day key and the printed dates use one zone: UTC with the UTC option,
// local time otherwise. 23:30 UTC on 1 December is already 2 December at +2.
func TestTrendDayZone(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("test", 2*3600)
	t.Cleanup(func() { time.Local = old })
	line := fixtureLine("a000000000000001", "2026-12-01T23:30:00.000Z", nil)
	at, _ := line.Time()
	log := &Log{Entries: []Entry{{Line: line, At: at}}}
	utcDoc, _ := Trend(log, TrendQuery{By: ByDay, UTC: true})
	localDoc, _ := Trend(log, TrendQuery{By: ByDay})
	if utcDoc.Rows[0].Key != "2026-12-01" || localDoc.Rows[0].Key != "2026-12-02" {
		t.Fatalf("keys %s and %s", utcDoc.Rows[0].Key, localDoc.Rows[0].Key)
	}
	var buf bytes.Buffer
	RenderTrend(&buf, localDoc, TextOptions{UTC: true}) // the doc's zone wins
	if !strings.Contains(buf.String(), "2026-12-02 to 2026-12-02") {
		t.Fatalf("header dates must be in the grouping zone:\n%s", buf.String())
	}
}

// ms per audio second is the median over the runs that carry audio_seconds,
// and null when none does.
func TestTrendMSPerAudioSecond(t *testing.T) {
	log := trendLog(trendBatch{rev: "aaaaaaaaaaaa", runs: 3, wall: 100})
	log.Entries[0].Line.Result = map[string]any{"audio_seconds": 10.0} // 10 ms/s
	log.Entries[1].Line.Result = map[string]any{"audio_seconds": 2.0}  // 50 ms/s
	log.Entries[2].Line.Result = map[string]any{"audio_seconds": 0.0}  // ignored
	doc, _ := Trend(log, TrendQuery{})
	if p := doc.Rows[0].MSPerAudioS; p == nil || *p != 30 {
		t.Fatalf("got %v, want 30 (median of 10 and 50)", p)
	}
	none, _ := Trend(trendLog(trendBatch{rev: "aaaaaaaaaaaa", runs: 2, wall: 100}), TrendQuery{})
	data, _ := json.Marshal(none.Rows[0])
	if none.Rows[0].MSPerAudioS != nil || !strings.Contains(string(data), `"ms_per_audio_s":null`) {
		t.Fatalf("want null: %s", data)
	}
}
