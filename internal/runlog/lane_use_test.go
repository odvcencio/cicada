package runlog

import (
	"encoding/json"
	"strings"
	"testing"
)

// The lane use of a render is kept in the run line and read back; a line
// without it (an older one) reads as nil.
func TestLaneUseRoundTrips(t *testing.T) {
	e := newEnv(t, t.TempDir())
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	r.SetLaneUse(LaneUse{Jobs: 4, Lanes: 1, SerialReason: "one_track"})
	line := r.line
	data, err := line.encode()
	if err != nil || !strings.Contains(string(data), `"lane_use":{"jobs":4,"lanes":1,"serial_reason":"one_track"}`) {
		t.Fatalf("%v\n%s", err, data)
	}
	var back Line
	if err := json.Unmarshal(data, &back); err != nil || back.LaneUse == nil || *back.LaneUse != (LaneUse{Jobs: 4, Lanes: 1, SerialReason: "one_track"}) {
		t.Fatalf("%v %+v", err, back.LaneUse)
	}
	var old Line
	if err := json.Unmarshal([]byte(`{"schema":"cicada.run.v1"}`), &old); err != nil || old.LaneUse != nil {
		t.Fatalf("an older line has lane use %+v", old.LaneUse)
	}
}
