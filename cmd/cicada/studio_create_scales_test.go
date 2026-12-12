package main

import "testing"

func TestProgressionLabelsPerScale(t *testing.T) {
	majorFeel := map[string]string{"dreamy": "I - vi - IV - V", "driving": "I - V - vi - IV", "lift": "IV - V - I - vi", "tension": "ii - V - iii - vi"}
	minorFeel := map[string]string{"dreamy": "i - VI - III - VII", "driving": "i - VII - VI - VII", "lift": "iv - VI - i - v", "tension": "i - iv - v - ii"}
	want := map[string]map[string]string{
		// The eight old scales keep today's labels, mixo's loose V included.
		"major": majorFeel, "mixo": majorFeel, "majpent": majorFeel,
		"minor": minorFeel, "dorian": minorFeel, "phrygian": minorFeel, "harmonic": minorFeel, "pent": minorFeel, "blues": minorFeel,
		// The new scales derive each label from their own triads.
		"lydian":  {"dreamy": "I - vi - #iv° - V", "driving": "I - V - vi - #iv°", "lift": "#iv° - V - I - vi", "tension": "II - V - iii - vi"},
		"locrian": {"dreamy": "i° - bVI - biii - bvii", "driving": "i° - bvii - bVI - bvii", "lift": "iv - bVI - i° - bV", "tension": "i° - iv - bV - bII"},
		"melodic": {"dreamy": "i - vi° - bIII+ - vii°", "driving": "i - vii° - vi° - vii°", "lift": "IV - vi° - i - V", "tension": "i - IV - V - ii"},
	}
	for scale, presets := range want {
		for preset, roman := range presets {
			_, got, err := diatonicProgression("c", scale, preset, 3)
			if err != nil {
				t.Fatal(scale, preset, err)
			}
			if got != roman {
				t.Errorf("%s %s = %q, want %q", scale, preset, got, roman)
			}
		}
	}
}
