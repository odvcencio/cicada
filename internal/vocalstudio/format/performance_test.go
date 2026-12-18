package format

import (
	"strings"
	"testing"
)

func TestPortablePerformance(t *testing.T) {
	const patch = `{"root":48,"wave":0,"chord":0,"mix":0,"attack":8,"release":70,"brightness":55,"clarity":30}`
	const valid = `{"schema":"cicada.vocoder.performance.v1","rate":48000,"frames":806,"events":[{"frame":0,"patch":` + patch + `},{"frame":805,"patch":` + patch + `}]}`
	events, n, err := ParsePerformance([]byte(valid))
	if err != nil || n != 806 || len(events) != 2 || events[1].Frame != 805 || events[1].Patch.Root != 48 {
		t.Fatalf("decoded %v %d %v", events, n, err)
	}
	for _, bad := range []string{
		valid + valid, strings.Replace(valid, `"mix":0,`, "", 1), strings.Replace(valid, `"mix":0`, `"mix":null`, 1),
		strings.Replace(valid, `"mix":0`, `"mix":0,"mix":0`, 1), strings.Replace(valid, "805", "806", 1),
		strings.Replace(valid, "805", "0", 1), strings.Replace(valid, "48000", "44100", 1),
		strings.Replace(valid, `"root":48`, `"root":85`, 1), strings.Repeat(" ", 1<<20) + valid,
	} {
		if _, _, err := ParsePerformance([]byte(bad)); err == nil {
			t.Fatal("accepted malformed performance")
		}
	}
}
