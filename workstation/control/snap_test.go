package control

import "testing"

func TestStepSnap(t *testing.T) {
	enabled := []string{"3840", "960", "480", "320", "240", "160", "120", "1"}

	if got := StepSnap("240", enabled, 1); got != "160" {
		t.Fatalf("narrower from 240 = %q, want 160", got)
	}
	if got := StepSnap("240", enabled, -1); got != "320" {
		t.Fatalf("wider from 240 = %q, want 320", got)
	}
	if got := StepSnap("120", enabled, 1); got != "120" {
		t.Fatalf("narrower clamp at 120 = %q, want 120", got)
	}
	if got := StepSnap("3840", enabled, -1); got != "3840" {
		t.Fatalf("wider clamp at 3840 = %q, want 3840", got)
	}
	if got := StepSnap("1", enabled, -1); got != "120" {
		t.Fatalf("wider from off = %q, want 120", got)
	}
	if got := StepSnap("1", enabled, 1); got != "120" {
		t.Fatalf("narrower from off = %q, want 120", got)
	}
	if got := StepSnap("240", []string{"1"}, 1); got != "240" {
		t.Fatalf("empty grid list = %q, want 240", got)
	}
}

func TestToggleTripletSnap(t *testing.T) {
	enabled := []string{"3840", "960", "480", "320", "240", "160", "120", "1"}

	cases := []struct {
		in, want string
	}{
		{"480", "320"},
		{"320", "480"},
		{"240", "160"},
		{"160", "240"},
		{"960", "320"},
		{"120", "160"},
		{"1", "160"},
	}
	for _, tc := range cases {
		if got := ToggleTripletSnap(tc.in, enabled); got != tc.want {
			t.Errorf("ToggleTripletSnap(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := ToggleTripletSnap("480", []string{"480", "240", "1"}); got != "480" {
		t.Fatalf("without triplet options = %q, want 480", got)
	}
}

func TestToggleSnapEnabled(t *testing.T) {
	enabled := []string{"3840", "960", "480", "320", "240", "160", "120", "1"}

	next, remembered := ToggleSnapEnabled("320", "", enabled)
	if next != "1" || remembered != "320" {
		t.Fatalf("disable snap = (%q, %q), want (1, 320)", next, remembered)
	}
	next, remembered = ToggleSnapEnabled(next, remembered, enabled)
	if next != "320" || remembered != "" {
		t.Fatalf("restore snap = (%q, %q), want (320, \"\")", next, remembered)
	}
	next, remembered = ToggleSnapEnabled("1", "", enabled)
	if next != "240" || remembered != "" {
		t.Fatalf("enable default fallback = (%q, %q), want (240, \"\")", next, remembered)
	}
	next, remembered = ToggleSnapEnabled("1", "80", enabled)
	if next != "240" || remembered != "" {
		t.Fatalf("stale remembered fallback = (%q, %q), want (240, \"\")", next, remembered)
	}
}
