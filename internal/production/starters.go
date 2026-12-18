package production

// Designs returns fresh, editable examples for the blank-instrument workspace.
func Designs() []Patch {
	return []Patch{
		{
			ID: "felt-orbit", Title: "Felt Orbit", Description: "Try a higher sweep to brighten the first instant of each note.",
			Instrument: "synth", Colour: 0.42, Motion: 0.16, AttackMS: 7, ReleaseMS: 460,
			LevelDB: -9, DelayDB: -60, PlateDB: -60, Notes: Blank().Notes,
			Synth: &Synth{Mode: "poly", Filter: "svf", Resonance: 0.18, DecayMS: 230, Sustain: 0.14, RateHz: 3.2, Route: "filter", Sweep: 1.25,
				Sources: []Oscillator{{"sine", 0, 0, 0.8}, {"sine", 12, 0, 0.15}, {"sine", 19, 2, 0.08}}},
			Chain: "rack", Rack: []Stage{
				{Kind: "chorus", Values: map[string]float64{"rate": 0.35, "depth": 2.4, "spread": 0.72, "mix": 0.14}},
			},
		},
		{
			ID: "motor-glass", Title: "Motor Glass", Description: "Raise the drive mix to 0.3, then bypass the compressor to hear its effect on the attack.",
			Instrument: "synth", Colour: 0.23, Motion: 0.12, AttackMS: 8, ReleaseMS: 190,
			LevelDB: -9, DelayDB: -60, PlateDB: -60, Notes: Blank().Notes,
			Synth: &Synth{Mode: "mono", Filter: "svf", Resonance: 0.2, DecayMS: 320, Sustain: 0.48, RateHz: 2.4, Route: "filter", Sweep: 1.2,
				Sources: []Oscillator{{"saw", 0, 0, 0.4}, {"sine", -12, 0, 0.78}}},
			Chain: "rack", Rack: []Stage{
				{Kind: "drive", Values: map[string]float64{"gain": 4.5, "tone": 4200, "mix": 0.18}},
				{Kind: "comp", Values: map[string]float64{"threshold": -19, "ratio": 2.5, "knee": 5, "attack": 18, "release": 110, "makeup": 0.5, "mix": 0.65}},
			},
		},
		{
			ID: "night-kite", Title: "Night Kite", Description: "Raise the chorus mix to spread the two detuned sine waves further apart.",
			Instrument: "synth", Colour: 0.48, Motion: 0.18, AttackMS: 1100, ReleaseMS: 1600,
			LevelDB: -9, DelayDB: -60, PlateDB: -24, Notes: Blank().Notes,
			Synth: &Synth{Mode: "poly", Filter: "svf", Resonance: 0.12, DecayMS: 850, Sustain: 0.72, RateHz: 0.28, Route: "filter", Sweep: 0.35,
				Sources: []Oscillator{{"sine", 0, -4, 0.75}, {"sine", 0, 4, 0.68}, {"saw", 0, 0, 0.14}}},
			Chain: "rack", Rack: []Stage{
				{Kind: "chorus", Values: map[string]float64{"rate": 0.3, "depth": 3, "spread": 0.9, "mix": 0.22}},
			},
		},
		{
			ID: "paper-radio", Title: "Paper Radio", Description: "Move Soft drive ahead of Low cut to hear how the filter changes the distortion.",
			Instrument: "synth", Colour: 0.5, Motion: 0.18, AttackMS: 7, ReleaseMS: 390,
			LevelDB: -9, DelayDB: -60, PlateDB: -60, Notes: Blank().Notes,
			Synth: &Synth{Mode: "mono", Filter: "svf", Resonance: 0.2, DecayMS: 320, Sustain: 0.4, RateHz: 3.2, Route: "filter", Sweep: 0.25,
				Sources: []Oscillator{{"pulse", 0, 0, 0.8}, {"noise", 0, 0, 0.045}}},
			Chain: "rack", Rack: []Stage{
				{Kind: "highpass", Values: map[string]float64{"frequency": 330, "q": 0.7}},
				{Kind: "drive", Values: map[string]float64{"gain": 6, "tone": 9500, "mix": 0.26}},
			},
		},
	}
}
