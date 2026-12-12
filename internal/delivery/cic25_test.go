package delivery

import "testing"

func fptr(v float64) *float64 { return &v }

// CIC-25: each preset option resolves independently of the others. An
// explicit value (false-like zeros included) wins, then the preset, then
// the default; a nil preset resolves to the explicit value or the default.
func TestCIC25ResolveOptionsIndependently(t *testing.T) {
	for _, name := range PresetNames() {
		preset := Presets[name]
		p := preset
		if got := ResolveToleranceLU(nil, &p); preset.LoudnessLUFS != nil && got != preset.ToleranceLU {
			t.Errorf("%s tolerance = %v, want preset %v", name, got, preset.ToleranceLU)
		}
		if got := ResolveToleranceLU(fptr(1.5), &p); got != 1.5 {
			t.Errorf("%s explicit tolerance 1.5 = %v, want 1.5", name, got)
		}
		if got := ResolveToleranceLU(fptr(0), &p); got != 0 {
			t.Errorf("%s explicit tolerance 0 = %v, want preserved 0", name, got)
		}
		if got := ResolveLoudnessLUFS(fptr(-20), &p); got == nil || *got != -20 {
			t.Errorf("%s explicit loudness = %v, want -20", name, got)
		}
		if got := ResolveLoudnessLUFS(nil, &p); preset.LoudnessLUFS == nil {
			if got != nil {
				t.Errorf("%s loudness = %v, want nil (preset has no target)", name, *got)
			}
		} else if got == nil || *got != *preset.LoudnessLUFS {
			t.Errorf("%s preset loudness = %v, want %v", name, got, *preset.LoudnessLUFS)
		}
		if got, ok := ResolveTruePeakDBTP(nil, &p); !ok || got != preset.TruePeakDBTP {
			t.Errorf("%s preset ceiling = %v, %v; want %v", name, got, ok, preset.TruePeakDBTP)
		}
		if got, ok := ResolveTruePeakDBTP(fptr(-3), &p); !ok || got != -3 {
			t.Errorf("%s explicit ceiling = %v, %v; want -3", name, got, ok)
		}
	}
	// No preset (a score export): explicit or default, for every option.
	if got := ResolveToleranceLU(nil, nil); got != DefaultToleranceLU {
		t.Errorf("nil preset tolerance = %v, want default %v", got, DefaultToleranceLU)
	}
	if got := ResolveToleranceLU(fptr(0), nil); got != 0 {
		t.Errorf("nil preset explicit 0 tolerance = %v, want 0", got)
	}
	if got := ResolveLoudnessLUFS(nil, nil); got != nil {
		t.Errorf("nil preset loudness = %v, want nil", *got)
	}
	if _, ok := ResolveTruePeakDBTP(nil, nil); ok {
		t.Error("nil preset ceiling reported as supplied")
	}
	// Resolved preset values are copies: mutating one must not move the preset.
	atsc := Presets["atsc-a85"]
	got := ResolveLoudnessLUFS(nil, &atsc)
	*got = 0
	if *Presets["atsc-a85"].LoudnessLUFS != -24 {
		t.Error("resolved loudness aliases the preset value")
	}
}
