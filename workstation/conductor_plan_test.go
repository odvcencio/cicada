package main

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

// conductorPlanFixture is an arrangement project with seven tracks and
// one placement spanning the given number of bars, so the song length is
// defined purely by the placement end on the project's meter. One tempo
// step already sits at bar 2.
func conductorPlanFixture(meter *project.Meter, bars int) *project.Project {
	p := &project.Project{
		Format:     project.FormatID2,
		Version:    2,
		Edition:    2,
		TempoMilli: 120000,
		Tracks: []project.Track{
			{ID: "bass"}, {ID: "lead"}, {ID: "pad"}, {ID: "keys"},
			{ID: "vox"}, {ID: "drums"}, {ID: "tail"},
		},
		Arrange: &project.Arrangement{
			Placements: []project.Placement{{ID: "opening", Track: "bass", Content: "pulse"}},
			Tempos:     []project.TempoChange{{Bar: 1, BPMMilli: 90000}},
		},
		Meter: meter,
	}
	if meter != nil {
		p.Format, p.Version = project.FormatID3, 3
	}
	p.Arrange.Placements[0].LengthTicks = int64(bars) * p.MeterMap().BarTicks(0)
	return p
}

func conductorBarTick(p *project.Project, bar int) int64 {
	return p.MeterMap().BarStart(int64(bar - 1))
}

func conductorTempos(t *testing.T, intents []edit.Intent) []*edit.SetArrangementTempo {
	t.Helper()
	var out []*edit.SetArrangementTempo
	for _, intent := range intents {
		switch in := intent.(type) {
		case *edit.SetArrangementTempo:
			out = append(out, in)
		case *edit.SetAutomationPoint:
		default:
			t.Fatalf("unexpected intent %T", intent)
		}
	}
	return out
}

func conductorLevels(t *testing.T, intents []edit.Intent) []*edit.SetAutomationPoint {
	t.Helper()
	var out []*edit.SetAutomationPoint
	for _, intent := range intents {
		switch in := intent.(type) {
		case *edit.SetAutomationPoint:
			out = append(out, in)
		case *edit.SetArrangementTempo:
		default:
			t.Fatalf("unexpected intent %T", intent)
		}
	}
	return out
}

func TestConductorPlanLinearUpdatesExistingTempoAndLanePoints(t *testing.T) {
	p := conductorPlanFixture(nil, 8)
	level := -6.0
	// The bass lane already has points on both endpoint bars; the lead
	// lane has none, so bass updates and lead adds.
	p.Automation = []project.AutomationLane{{
		Path: "bass.level",
		Points: []project.AutomationPoint{
			{Tick: conductorBarTick(p, 2), Value: project.SceneValue{Unit: "db", Number: &level}, Shape: "linear"},
			{Tick: conductorBarTick(p, 5), Value: project.SceneValue{Unit: "db", Number: &level}, Shape: "linear"},
		},
	}}

	intents, err := conductorPlan(p, 2, 5, 90, 150, "linear", []string{"bass", "lead"}, -12, -3)
	if err != nil {
		t.Fatal(err)
	}
	if len(intents) != 8 {
		t.Fatalf("got %d intents, want 4 tempo + 4 level", len(intents))
	}

	tempos := conductorTempos(t, intents)
	wantTempos := []struct{ at, value, oldAt string }{
		{"@2.1.1", "90", "@2.1.1"}, // bar 2 already has a step: update it.
		{"@3.1.1", "110", ""},
		{"@4.1.1", "130", ""},
		{"@5.1.1", "150", ""},
	}
	if len(tempos) != len(wantTempos) {
		t.Fatalf("got %d tempo intents, want %d", len(tempos), len(wantTempos))
	}
	for i, want := range wantTempos {
		got := tempos[i]
		if got.At != want.at || got.Value != want.value || got.OldAt != want.oldAt {
			t.Errorf("tempo %d: got at=%s value=%s oldat=%s, want %s %s oldat=%q", i, got.At, got.Value, got.OldAt, want.at, want.value, want.oldAt)
		}
	}

	levels := conductorLevels(t, intents)
	wantLevels := []struct{ entity, at, value, oldAt string }{
		{"param:bass.level", "@2.1.1", "-12dB", "@2.1.1"},
		{"param:bass.level", "@5.1.1", "-3dB", "@5.1.1"},
		{"param:lead.level", "@2.1.1", "-12dB", ""},
		{"param:lead.level", "@5.1.1", "-3dB", ""},
	}
	if len(levels) != len(wantLevels) {
		t.Fatalf("got %d level intents, want %d", len(levels), len(wantLevels))
	}
	for i, want := range wantLevels {
		got := levels[i]
		if string(got.Entity) != want.entity || got.At != want.at || got.Value != want.value || got.OldAt != want.oldAt || got.Shape != "linear" || got.Curve != 0 {
			t.Errorf("level %d: got entity=%s at=%s value=%s oldat=%s shape=%s curve=%g", i, got.Entity, got.At, got.Value, got.OldAt, got.Shape, got.Curve)
		}
	}
}

func TestConductorPlanSmoothCurveEndpointsAndBoundaries(t *testing.T) {
	p := conductorPlanFixture(nil, 8)

	// Smoothstep over four spans: 0, 5/32, 1/2, 27/32, 1.
	intents, err := conductorPlan(p, 1, 5, 100, 180, "smooth", nil, -6, 6)
	if err != nil {
		t.Fatal(err)
	}
	tempos := conductorTempos(t, intents)
	want := []string{"100", "112.5", "140", "167.5", "180"}
	if len(tempos) != len(want) {
		t.Fatalf("got %d tempo intents, want %d (and no level intents)", len(tempos), len(want))
	}
	for i, value := range want {
		if tempos[i].Value != value {
			t.Errorf("tempo %d: got %s BPM, want %s", i, tempos[i].Value, value)
		}
	}
	if got := conductorLevels(t, intents); len(got) != 0 {
		t.Fatalf("no tracks selected, got %d level intents", len(got))
	}

	// The extreme valid values ride through unchanged at the endpoints,
	// and a smooth lane carries the smooth shape on both points.
	intents, err = conductorPlan(p, 1, 2, 20, 300, "smooth", []string{"bass"}, -60, 6)
	if err != nil {
		t.Fatal(err)
	}
	tempos, levels := conductorTempos(t, intents), conductorLevels(t, intents)
	if len(tempos) != 2 || tempos[0].Value != "20" || tempos[1].Value != "300" {
		t.Fatalf("boundary tempos: %+v", tempos)
	}
	if len(levels) != 2 || levels[0].Value != "-60dB" || levels[1].Value != "6dB" || levels[0].Shape != "smooth" || levels[1].Shape != "smooth" {
		t.Fatalf("boundary levels: %+v", levels)
	}
}

func TestConductorPlanThreeFourMeterUsesMeterTicks(t *testing.T) {
	p := conductorPlanFixture(&project.Meter{Numerator: 3, Denominator: 4}, 6)
	if got := conductorBarTick(p, 4); got != 8640 {
		t.Fatalf("3/4 bar 4 starts at tick %d, want 8640", got)
	}
	p.Arrange.Tempos = []project.TempoChange{{Bar: 2, BPMMilli: 80000}} // bar 3
	level := -6.0
	// The existing point sits on the 3/4 tick of bar 4; a 4/4 reading
	// would look for it at tick 11520 and miss it.
	p.Automation = []project.AutomationLane{{
		Path:   "bass.level",
		Points: []project.AutomationPoint{{Tick: conductorBarTick(p, 4), Value: project.SceneValue{Unit: "db", Number: &level}, Shape: "linear"}},
	}}

	intents, err := conductorPlan(p, 2, 4, 120, 150, "linear", []string{"bass"}, -9, -3)
	if err != nil {
		t.Fatal(err)
	}
	tempos, levels := conductorTempos(t, intents), conductorLevels(t, intents)
	if len(tempos) != 3 || tempos[0].Value != "120" || tempos[1].Value != "135" || tempos[2].Value != "150" || tempos[1].OldAt != "@3.1.1" {
		t.Fatalf("3/4 tempos: %+v", tempos)
	}
	if len(levels) != 2 || levels[0].OldAt != "" || levels[1].OldAt != "@4.1.1" {
		t.Fatalf("3/4 levels: %+v", levels)
	}
}

func TestConductorPlanRefusesIntermediateLevelPoint(t *testing.T) {
	p := conductorPlanFixture(nil, 8)
	level := -6.0
	middle := project.AutomationPoint{Tick: conductorBarTick(p, 3), Value: project.SceneValue{Unit: "db", Number: &level}, Shape: "linear"}
	p.Automation = []project.AutomationLane{
		{Path: "bass.level", Points: []project.AutomationPoint{middle}},
		{Path: "lead.level", Points: []project.AutomationPoint{middle}},
	}

	// An intermediate point on an unselected track does not block a plan
	// that selects only pad…
	if _, err := conductorPlan(p, 2, 5, 90, 150, "linear", []string{"pad"}, -12, -3); err != nil {
		t.Fatalf("unselected lane blocked the plan: %v", err)
	}
	// …but selecting a lane that holds one refuses outright, rather
	// than erasing the point or ramping through it.
	for _, track := range []string{"bass", "lead"} {
		intents, err := conductorPlan(p, 2, 5, 90, 150, "linear", []string{track}, -12, -3)
		if err == nil || intents != nil {
			t.Fatalf("%s: got intents=%v err=%v, want a refusal with no intents", track, intents, err)
		}
		if !strings.Contains(err.Error(), track+".level") || !strings.Contains(err.Error(), "strictly between") {
			t.Errorf("%s: refusal %q does not name the lane and the intermediate point", track, err)
		}
	}
}

func TestConductorPlanSixteenPointAndSixTrackBoundaries(t *testing.T) {
	p := conductorPlanFixture(nil, 20)
	intents, err := conductorPlan(p, 1, 16, 60, 220, "linear", []string{"bass", "lead", "pad", "keys", "vox", "drums"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tempos := conductorTempos(t, intents)
	if len(tempos) != 16 || tempos[0].Value != "60" || tempos[15].Value != "220" {
		t.Fatalf("16-bar tempos: %d intents, first/last %+v", len(tempos), tempos)
	}
	if got := len(conductorLevels(t, intents)); got != 12 {
		t.Fatalf("got %d level intents for six tracks, want 12", got)
	}
}

func TestConductorPlanRejectsInvalidCombinations(t *testing.T) {
	type args struct {
		first, last, fromBPM, toBPM int
		curve                       string
		tracks                      []string
		fromDB, toDB                int
	}
	base := args{first: 2, last: 5, fromBPM: 90, toBPM: 150, curve: "linear", tracks: []string{"bass"}, fromDB: -12, toDB: -3}

	cases := []struct {
		name       string
		nilProject bool
		bars       int
		meter      *project.Meter
		mutateP    func(*project.Project)
		mutate     func(*args)
	}{
		{name: "nil project", nilProject: true},
		{name: "no arrangement", mutateP: func(p *project.Project) { p.Arrange = nil }},
		{name: "unknown curve", mutate: func(a *args) { a.curve = "step" }},
		{name: "empty curve", mutate: func(a *args) { a.curve = "" }},
		{name: "tempo below range", mutate: func(a *args) { a.fromBPM = 19 }},
		{name: "tempo above range", mutate: func(a *args) { a.toBPM = 301 }},
		{name: "level below range", mutate: func(a *args) { a.fromDB = -61 }},
		{name: "level above range", mutate: func(a *args) { a.toDB = 7 }},
		{name: "first bar zero", mutate: func(a *args) { a.first = 0 }},
		{name: "last before first", mutate: func(a *args) { a.first, a.last = 5, 2 }},
		{name: "single bar", mutate: func(a *args) { a.first, a.last = 3, 3 }},
		{name: "seventeen points", bars: 20, mutate: func(a *args) { a.first, a.last = 1, 17 }},
		{name: "last bar beyond the song", mutate: func(a *args) { a.last = 9 }},
		{name: "duplicate track", mutate: func(a *args) { a.tracks = []string{"bass", "bass"} }},
		{name: "unknown track", mutate: func(a *args) { a.tracks = []string{"nope"} }},
		{name: "empty track", mutate: func(a *args) { a.tracks = []string{""} }},
		{name: "seven tracks", mutate: func(a *args) {
			a.tracks = []string{"bass", "lead", "pad", "keys", "vox", "drums", "tail"}
		}},
		{name: "no bars in arrangement", mutateP: func(p *project.Project) { p.Arrange.Placements = nil }},
		{name: "meter denominator three", meter: &project.Meter{Numerator: 4, Denominator: 3}},
		{name: "meter numerator zero", meter: &project.Meter{Numerator: 0, Denominator: 4}},
		{name: "meter groups do not add up", meter: &project.Meter{Numerator: 3, Denominator: 4, Groups: []int{2, 2}}},
		{name: "meter group zero", meter: &project.Meter{Numerator: 3, Denominator: 4, Groups: []int{0, 3}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bars := tc.bars
			if bars == 0 {
				bars = 8
			}
			var p *project.Project
			if !tc.nilProject {
				p = conductorPlanFixture(tc.meter, bars)
				if tc.mutateP != nil {
					tc.mutateP(p)
				}
			}
			a := base
			if tc.mutate != nil {
				tc.mutate(&a)
			}
			intents, err := conductorPlan(p, a.first, a.last, a.fromBPM, a.toBPM, a.curve, a.tracks, a.fromDB, a.toDB)
			if err == nil {
				t.Fatalf("accepted: intents=%v", intents)
			}
			if intents != nil {
				t.Fatalf("refusal returned %d intents alongside %v", len(intents), err)
			}
		})
	}
}
