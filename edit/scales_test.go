package edit

import (
	"reflect"
	"sort"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestScalesMatchNotation(t *testing.T) {
	got := append([]string(nil), projectScales...)
	sort.Strings(got)
	if want := notation.ScaleNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("projectScales = %v, want %v", got, want)
	}
}

func TestScaleLockValuesAcceptNewScales(t *testing.T) {
	have := map[string]bool{}
	for _, v := range midiFXScaleLocks {
		have[v] = true
	}
	for _, name := range []string{"lydian", "locrian", "melodic", "majpent"} {
		if !have[name] {
			t.Fatalf("scale_lock values lack %s", name)
		}
	}
}
