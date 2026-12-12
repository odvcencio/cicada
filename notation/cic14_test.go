package notation

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/musictime"
)

func TestCIC14GridAndArrangementAgree(t *testing.T) {
	for _, tc := range []struct {
		value    string
		grid     uint16
		arrTicks int64
		gridErr  bool
		arrErr   bool
	}{
		{"1/8t", 320, 320, false, false},
		{"1/8T", 320, 320, false, false},
		{"1/8.", 720, 720, false, false},
		{"1/4", 960, 960, false, false},
		{"1/3840", 0, 1, true, false},
		{"3/2", 0, 5760, true, false},
		{"1/7", 0, 0, true, true},
		{"1/0", 0, 0, true, true},
		{"999999999999999999999999/1", 0, 0, true, true},
		{"1/999999999999999999999999", 0, 0, true, true},
	} {
		grid, gerr := GridTicks(tc.value)
		arr, aerr := MusicalTicks(seq.MeterMap{}, tc.value, false)
		if tc.gridErr && gerr == nil {
			t.Errorf("GridTicks(%q) = %d, want error", tc.value, grid)
		}
		if !tc.gridErr && (gerr != nil || grid != tc.grid) {
			t.Errorf("GridTicks(%q) = %d, %v; want %d", tc.value, grid, gerr, tc.grid)
		}
		if tc.arrErr && aerr == nil {
			t.Errorf("MusicalTicks(%q) = %d, want error", tc.value, arr)
		}
		if !tc.arrErr && (aerr != nil || arr != tc.arrTicks) {
			t.Errorf("MusicalTicks(%q) = %d, %v; want %d", tc.value, arr, aerr, tc.arrTicks)
		}
		if gerr == nil && aerr == nil && int64(grid) != arr {
			t.Errorf("%q: grid %d != arrangement %d", tc.value, grid, arr)
		}
	}
}

func TestCIC14AmbiguousLeadingZeroBothCallers(t *testing.T) {
	for _, fn := range []struct {
		name string
		call func(string) error
	}{
		{"grid", func(s string) error { _, e := GridTicks(s); return e }},
		{"arrangement", func(s string) error { _, e := MusicalTicks(seq.MeterMap{}, s, false); return e }},
	} {
		err := fn.call("1/010")
		if err == nil {
			t.Fatalf("%s accepted 1/010", fn.name)
		}
		var amb *musictime.AmbiguousDivisionError
		if !errors.As(err, &amb) {
			t.Errorf("%s 1/010 error %T %v is not AmbiguousDivisionError", fn.name, err, err)
			continue
		}
		if amb.LegacyRewrite != "1/8" || amb.DecimalRewrite != "1/10" {
			t.Errorf("%s 1/010 rewrites legacy %q decimal %q", fn.name, amb.LegacyRewrite, amb.DecimalRewrite)
		}
	}
}

func TestCIC14PlacementDivisionRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		length string
		ticks  int64
	}{
		{"1/8t", 320},
		{"1/8T", 320},
		{"1/8.", 720},
		{"1/3840", 1},
	} {
		source := bytes.Replace([]byte(arrangeFixture), []byte("length = 1/2"), []byte("length = "+tc.length), 1)
		s, ds := Parse(source)
		if parseHasErrors(ds) {
			t.Fatalf("length %s: %v", tc.length, ds)
		}
		if s.Arrange.Placements[0].LengthTicks != tc.ticks {
			t.Fatalf("length %s: ticks %d, want %d", tc.length, s.Arrange.Placements[0].LengthTicks, tc.ticks)
		}
		doc, err := ParseDocument(source)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(Print(doc), source) {
			t.Fatalf("length %s: source changed:\n%s", tc.length, Print(doc))
		}
		formatted, err := Format(doc)
		if err != nil {
			t.Fatal(err)
		}
		after, ds := Parse(formatted)
		if parseHasErrors(ds) || after.Arrange.Placements[0].LengthTicks != tc.ticks {
			t.Fatalf("length %s formatted %q: %v ticks %d", tc.length, formatted, ds, after.Arrange.Placements[0].LengthTicks)
		}
	}
}

func TestCIC14AmbiguousPlacementDiagnostic(t *testing.T) {
	source := bytes.Replace([]byte(arrangeFixture), []byte("length = 1/2"), []byte("length = 1/010"), 1)
	_, ds := Parse(source)
	if !parseHasErrors(ds) {
		t.Fatalf("accepted length 1/010: %v", ds)
	}
	var messages []string
	for _, d := range ds {
		messages = append(messages, d.Message)
	}
	joined := strings.Join(messages, " ")
	if !strings.Contains(joined, "1/8") || !strings.Contains(joined, "1/10") {
		t.Fatalf("diagnostics %q do not offer rewrites", joined)
	}
	// The legacy rewrite keeps the old arrangement length (480 ticks).
	rewritten := bytes.Replace(source, []byte("length = 1/010"), []byte("length = 1/8"), 1)
	s, ds := Parse(rewritten)
	if parseHasErrors(ds) || s.Arrange.Placements[0].LengthTicks != 480 {
		t.Fatalf("rewritten: %v ticks %d", ds, s.Arrange.Placements[0].LengthTicks)
	}
}
