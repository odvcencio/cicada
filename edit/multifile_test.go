package edit_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

type multiFileCompiler struct {
	path  string
	files []notation.SourceFile
}

func (c multiFileCompiler) sources(source []byte, overrides map[string][]byte) []notation.SourceFile {
	files := append([]notation.SourceFile(nil), c.files...)
	for i := range files {
		if files[i].Path == c.path {
			files[i].Source = source
		} else if after, ok := overrides[files[i].Path]; ok {
			files[i].Source = after
		}
	}
	return files
}

func (c multiFileCompiler) parse(source []byte, files map[string][]byte) (*notation.Score, []notation.Diagnostic, error) {
	score, ds := notation.ParseFiles(c.sources(source, files), 2)
	return score, ds, nil
}

func (c multiFileCompiler) Compile(source []byte, overrides map[string][]byte) (*edits.Plan, error) {
	score, ds := notation.ParseFiles(c.sources(source, overrides), 2)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, fmt.Errorf("%s", d.Message)
		}
	}
	score, ds = notation.ResolvePresets(score)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, fmt.Errorf("%s", d.Message)
		}
	}
	p, ds := project.FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, fmt.Errorf("%s", d.Message)
		}
	}
	return project.EditPlan(p, source, c.sources(source, overrides)...), nil
}

func TestUpdateSamplePackPatchesOnlyTheOwningSourceAndPins(t *testing.T) {
	entry := []byte("cicada 2\ntrack lead bell {}\npattern line { c4 . }\nscene main { lead=line }\nsong { main }\n")
	oldPin, newPin := strings.Repeat("a", 64), strings.Repeat("b", 64)
	part := "// Keep the user's formatting.\r\nsampler bell {\r\n  pack  = \"packs/bell/manifest.json\" // old map\r\n  sha256=\"" + oldPin + "\"\r\n  root=c3 voices=8 release=120ms\r\n}\r\n"
	files := []notation.SourceFile{{Path: "main.cicada", Source: entry}, {Path: "instruments.cicada", Source: []byte(part)}}
	compiler := multiFileCompiler{path: files[0].Path, files: files}
	in := &edits.InstallSamplePack{Name: "bell", Manifest: "packs/new/manifest.json", SHA256: newPin, UpdateExisting: true}
	result, err := edits.Apply(entry, edits.Envelope{Version: edits.EnvelopeVersion, Revision: edits.Revision(entry), Intents: []edits.Intent{in}},
		edits.Options{Compiler: compiler, ParseProject: compiler.parse, Path: compiler.path, Edition: 2, Sources: files})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.ReplaceAll(strings.ReplaceAll(part, "packs/bell/manifest.json", in.Manifest), oldPin, newPin)
	if !bytes.Equal(result.Source, entry) || len(result.Files) != 1 || result.Files[0].Path != files[1].Path || string(result.Files[0].After) != want {
		t.Fatalf("revising a map changed another declaration or the sampler settings: %+v", result.Files)
	}
}

func TestEveryIntentRespectsMultiFileOwnership(t *testing.T) {
	patch, ok := instrument.FindPatch("warm-pad")
	if !ok {
		t.Fatal("warm-pad missing")
	}
	voice, err := patch.Source("voice")
	if err != nil {
		t.Fatal(err)
	}
	handmade, err := patch.Source("hand_voice")
	if err != nil {
		t.Fatal(err)
	}
	scene := "scene main { lead=melody keys=keys-line drums=beat vox=off lead.cutoff=700Hz }"
	part := "title \"Foreign\"\ntempo 120\nkey a minor\n" + voice + "\n" +
		"preset bright { instrument=acid cutoff=900Hz }\nfx grit drive {}\nbus submix { out = master }\n" +
		"track lead acid {}\ntrack keys voice {}\ntrack drums drums {}\ntrack vox audio {}\nmidi { port controller }\n" +
		"asset wave \"recorded.wav\" { sha256=\"" + strings.Repeat("a", 64) + "\" format=wav frames=480 rate=48000Hz channels=1 }\nclip hit wave { start=0frames end=480frames }\n" +
		"pattern melody acid steps=4 { c4^ . . . }\npattern beat drums steps=4 { bd: x... }\n" +
		"pattern keys-line notes steps=4 { c4 . . . }\n" +
		"pattern chords-line notes steps=4 { [c4 e4 g4] . [f4 a4 c5] . }\n" +
		"pattern empty acid steps=4 { . . . .\n bend: 0ct 0ct 0ct 0ct\n vibrato: 0ct 0ct 0ct 0ct\n pressure: 0 0 0 0\n timbre: 0.5 0.5 0.5 0.5\n}\n" +
		"pattern voices performance length=3840ticks { note 60 at=0ticks length=480ticks velocity=80; note 64 at=0ticks length=480ticks velocity=78; }\n" +
		"pattern played performance length=3840ticks { gesture-group touch { gesture at=0ticks bend=25ct pressure=0.2 timbre=0.5; } note 60 at=17ticks length=703ticks velocity=82 group=touch; }\n" +
		"lfo breathing { rate=1/4 }\nscene recording { lead=empty }\n" + scene + "\nscene other { lead=melody }\nsong { main*2 other recording }\n"
	// Every foreign line/column lands in valid unrelated entry-file comments,
	// so compilation cannot mask a writer that silently uses those offsets.
	entry := "cicada 2\n" + strings.Repeat("// entry sentinel "+strings.Repeat("x", 180)+"\n", strings.Count(part, "\n")+5)
	declaration := "sampler captured { asset=wave root=c4 mode=oneshot voices=4 }"
	oldPin, newPin := strings.Repeat("d", 64), strings.Repeat("e", 64)
	addAsset := &edits.AddAsset{Name: "take", Asset: edits.AssetFile{Path: "take.wav", SHA256: strings.Repeat("e", 64), Frames: 480, RateHz: 48000, Channels: 2}, Clip: "take-a", Track: "vox", At: "@9.1.1"}
	fixtures := map[string]edits.Intent{
		"editplacementselection":  &edits.EditPlacementSelection{Placements: []string{"original"}, Action: "move", At: "7680ticks"},
		"consolidateplacements":   &edits.ConsolidatePlacements{Placements: []string{"original", "second"}, Name: "merged"},
		"setmidimapping":          &edits.SetMIDIMapping{Port: "controller", Message: "cc", Channel: 1, Number: 74, Target: "lead.cutoff"},
		"setrhythm":               &edits.SetRhythm{Entity: "pattern:beat", Lane: "sd", Onsets: 1},
		"varyrhythm":              &edits.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "complement"},
		"revoicechords":           &edits.RevoiceChords{Entity: "pattern:chords-line", Low: 48, High: 72},
		"setchord":                &edits.SetChord{Entity: "step:keys-line/0", Notes: []int{60, 64, 67}, Hold: 2, Shared: "pattern"},
		"createpattern":           &edits.CreatePattern{Name: "new-phrase", Track: "keys", Steps: 16, Scene: "main"},
		"setperformancegroup":     &edits.SetPerformanceGroup{Entity: "pattern:played", Index: 0, Name: "swell"},
		"bindperformedgroup":      &edits.BindPerformedGroup{Entity: "pattern:played", NoteIndex: 0, Group: 0},
		"setsharedexpression":     &edits.SetSharedExpression{Entity: "pattern:played", GroupIndex: 0, Index: 0, Pressure: .7, Timbre: .5},
		"setperformedexpression":  &edits.SetPerformedExpression{Entity: "pattern:played", NoteIndex: 0, Index: 0, Tick: 123, PitchCents: 25, Pressure: .7, Timbre: .8},
		"drawperformedexpression": &edits.DrawPerformedExpression{Entity: "pattern:played", Lane: "bend", Samples: []edits.ExpressionSample{{NoteIndex: 0, Tick: 0, Value: 0}, {NoteIndex: 0, Tick: 240, Value: 150}}},
		"setperformednote":        &edits.SetPerformedNote{Entity: "pattern:played", Index: 0, Tick: 19, EndTick: 800, Pitch: 64, Velocity: 101},
		"resizeperformance":       &edits.ResizePerformance{Entity: "pattern:played", LengthTicks: 7680},
		"setsectionsize":          &edits.SetSectionSize{Name: "choir", Players: 6, Voices: 14},
		"shapetouch":              &edits.ShapeTouch{Entity: "pattern:played", StartVelocity: 71, EndVelocity: 87},
		"pickchords":              &edits.PickChords{Entity: "pattern:voices", Direction: "down", Spacing: 15},
		"developmotif":            &edits.DevelopMotif{Entity: "pattern:played", Operation: "answer", Semitones: 7},
		"singsyllables":           &edits.SingSyllables{Entity: "pattern:voices", Lyrics: "oo", Glide: 17},
		"applygroove":             &edits.ApplyGroove{Entity: "pattern:played", Guide: "voices", StepTicks: 240, Timing: 100, Velocity: 100},
		"scaleperformance":        &edits.ScalePerformance{Entity: "pattern:played", Numerator: 2, Denominator: 1},
		"shapeperformancepitch":   &edits.ShapePerformancePitch{Entity: "pattern:played", Operation: "transpose", Semitones: 12},
		"togglestep":              &edits.ToggleStep{Entity: "step:melody/0", Shared: "definition"},
		"setpitch":                &edits.SetPitch{Entity: "step:melody/0", Pitch: 62, Shared: "definition"},
		"togglemodifier":          &edits.ToggleModifier{Entity: "step:melody/0", Modifier: "accent", Shared: "definition"},
		"cyclestep":               &edits.CycleStep{Entity: "step:melody/0", Field: "chance", Shared: "definition"},
		"setdrumvelocity":         &edits.SetDrumVelocity{Entity: "step:beat/bd/0", Velocity: 80, Shared: "definition"},
		"setpatternsettings":      &edits.SetPatternSettings{Entity: "pattern:melody", Swing100: 5400, Gate: 50},
		"setpatternmidifx":        &edits.SetPatternMIDIFX{Entity: "pattern:melody", Arp: "updown", ArpRate: "1/16", ArpOctaves: 2, ArpGate: 80, Chord: "maj7", ScaleLock: "dorian", Strum: "20ms"},
		"setstep":                 &edits.SetStep{Entity: "step:melody/0", Mode: "note", Pitch: 62, Ratchet: 1, Chance: 100, Shared: "pattern"},
		"duplicatepattern":        &edits.DuplicatePattern{Entity: "pattern:melody", Name: "copy"},
		"setrange":                &edits.SetRange{Entity: "pattern:melody", Operation: "clear", First: 0, Last: 0, Shared: "pattern"},
		"editnotes":               &edits.EditNotes{Entity: "pattern:melody", Op: "move", Notes: []edits.NoteRef{{At: 0, Pitch: 60, Length: 240, Velocity: 100}}, DT: 240, Shared: "pattern"},
		"resizepattern":           &edits.ResizePattern{Entity: "pattern:melody", Length: 8, Shared: "pattern"},
		"bindscene":               &edits.BindScene{Scene: "main", Track: "lead", Pattern: "empty"},
		"movesongentry":           &edits.MoveSongEntry{Entity: "song:0", Target: 1},
		"setsongbars":             &edits.SetSongBars{Entity: "song:0", Bars: 4},
		"appendsongentry":         &edits.AppendSongEntry{Scene: "other", Bars: 2},
		"duplicatesongentry":      &edits.DuplicateSongEntry{Entity: "song:0"},
		"deletesongentry":         &edits.DeleteSongEntry{Entity: "song:0"},
		"setsongscene":            &edits.SetSongScene{Entity: "song:0", Scene: "other"},
		"setscenesetting":         &edits.SetSceneSetting{Entity: "setting:main/lead.cutoff", Value: json.RawMessage(`900`)},
		"removescenesetting":      &edits.RemoveSceneSetting{Entity: "setting:main/lead.cutoff"},
		"setclipsettings":         &edits.SetClipSettings{Entity: "clip:hit", Start: 10, End: 400, GainDB: -2},
		"warpclip":                &edits.WarpClip{Entity: "clip:hit", Map: "480:600"},
		"normalizeclip":           &edits.NormalizeClip{Entity: "clip:hit", Mode: "truepeak", Target: floatPtr(-1), Measured: floatPtr(-7.42)},
		"setplacementaudio":       &edits.SetPlacementAudio{Entity: "placement:foreign", Offset: func() *int64 { n := int64(0); return &n }()},
		"addaudiotrack":           &edits.AddAudioTrack{Name: "vox"},
		"setparam":                &edits.SetParam{Entity: "param:lead.level", Value: json.RawMessage(`-3`)},
		"masterpolish":            &edits.MasterPolish{Name: "finish"},
		"addeffect":               &edits.AddEffect{Name: "grit", EffectKind: "drive"},
		"removeeffect":            &edits.RemoveEffect{Name: "grit"},
		"addbus":                  &edits.AddBus{Name: "submix"},
		"addasset":                addAsset,
		"removebus":               &edits.RemoveBus{Bus: "submix"},
		"addtrack":                &edits.AddTrack{Name: "lead", Voice: "piano"},
		"deletetrack":             &edits.DeleteTrack{Track: "keys"},
		"settrackvoice":           &edits.SetTrackVoice{Track: "keys", Voice: "piano"},
		"addscene":                &edits.AddScene{Name: "main"},
		"duplicatescene":          &edits.DuplicateScene{Scene: "main", Name: "main-2"},
		"deletescene":             &edits.DeleteScene{Scene: "other", Cascade: true},
		"deletepattern":           &edits.DeletePattern{Pattern: "melody", Cascade: true},
		"rename":                  &edits.Rename{Entity: "track:lead", Name: "solo"},
		"renameentity":            &edits.RenameEntity{Entity: "bus:submix", Name: "sub"},
		"addpreset":               &edits.AddPreset{Preset: "warm-pad", Instrument: "voice", Track: "new-keys"},
		"addinstrument":           &edits.AddInstrument{Track: "handmade", Declaration: handmade},
		"insertlibraryitem":       &edits.InsertLibraryItem{Track: "lead", ImportPath: "part.cicada", Reference: "voice", ItemKind: "instrument"},
		"savepreset":              &edits.SavePreset{Track: "lead", Name: "bright", Declaration: "\npreset bright { instrument=acid cutoff=900Hz }\n"},
		"recordtake":              &edits.RecordTake{Recordings: []edits.Recording{{Track: "lead", Pattern: "empty", Notes: []edits.TakeNote{{Note: 60, Velocity: 90, EndTick: 120, Expressions: []edits.TakeExpression{{PitchCents: 50, Timbre: .5}}}}}}},
		"recordoverdub":           &edits.RecordOverdub{Track: "lead", Name: "lead-take", StartTick: 3840, LengthTicks: 3840, Notes: []edits.TakeNote{{Tick: 3857, EndTick: 4120, Note: 60, Velocity: 90}}},
		"installsamplepack":       &edits.InstallSamplePack{Track: "keys", Name: "grand", Manifest: "packs/grand/manifest.json", SHA256: strings.Repeat("e", 64)},
		"updatesoundpack":         &edits.UpdateSoundpack{Tracks: []string{"keys", "pad"}, FromSHA256: oldPin, Manifest: "packs/bench/new.json", SHA256: newPin},
		"selecttake":              &edits.SelectTake{ID: "selected", Track: "vox", Scene: "main", Rate: 48000, Channels: 1, Asset: edits.TakeAsset{Name: "selected", Path: "selected.wav", SHA256: strings.Repeat("b", 64), Frames: 480, RateHz: 48000, Channels: 1}},
		"publishrecorded":         &edits.PublishRecorded{Name: "captured", Declaration: declaration, Scene: "main", ScenePath: "part.cicada", Level: "-6dB", Note: "c4"},
		"setprojectsettings":      &edits.SetProjectSettings{Title: "Edited", TempoMilli: 130000, Root: "a", Scale: "minor"},
		"replacedeclaration":      &edits.ReplaceDeclaration{Declaration: "pattern", Name: "melody", Text: "pattern melody acid steps=4 { d4 . . . }"},
		"replacetext":             &edits.ReplaceText{},
		"moveclip":                &edits.MoveClip{Entity: "placement:foreign", AtTick: 3840},
		"resizeclip":              &edits.ResizeClip{Entity: "placement:foreign", LengthTicks: 3840},
		"splitclip":               &edits.SplitClip{Entity: "placement:foreign", AtTick: 3840},
		"duplicateclip":           &edits.DuplicateClip{Entity: "placement:foreign"},
		"deleteclip":              &edits.DeleteClip{Entity: "placement:foreign"},
		"convertsongtoarrange":    &edits.ConvertSongToArrange{},
		"updateplacement":         &edits.UpdatePlacement{Entity: "placement:foreign", Settings: &edits.PlacementSettings{At: "@2.1.1"}},
		"addplacement":            &edits.AddPlacement{Name: "ending", Settings: &edits.PlacementSettings{At: "@9.1.1", Length: "1bars", Track: "lead", Content: "melody"}},
		"copyplacement":           &edits.CopyPlacement{Entity: "placement:foreign", Name: "copy", Settings: &edits.PlacementSettings{At: "@9.1.1"}},
		"varyplacement":           &edits.VaryPlacement{Entity: "placement:foreign", Name: "independent"},
		"removeplacement":         &edits.RemovePlacement{Entity: "placement:foreign"},
		"setmarker":               &edits.SetMarker{Entity: "marker:foreign", Settings: &edits.PlacementSettings{At: "@2.1.1"}},
		"addmarker":               &edits.AddMarker{Name: "finish", Settings: &edits.PlacementSettings{At: "@9.1.1"}},
		"removemarker":            &edits.RemoveMarker{Entity: "marker:foreign"},
		"setarrangementtempo":     &edits.SetArrangementTempo{At: "@2.1.1", Value: "96"},
		"removearrangementtempo":  &edits.RemoveArrangementTempo{At: "@2.1.1"},
		"edittimelinetime":        &edits.EditTimelineTime{Action: "insert", Bar: 1, Bars: 1},
		"setautomationpoint":      &edits.SetAutomationPoint{Entity: "param:lead.level", At: "@2.1.1", Value: "-3dB"},
		"spliceautomationlane":    &edits.SpliceAutomationLane{Entity: "param:lead.level", Replace: true, Points: []edits.AutomationPointSpec{{At: "@2.1.1", Value: "-3dB", Shape: "linear"}}},
		"removeautomationpoint":   &edits.RemoveAutomationPoint{Entity: "param:lead.level", At: "@2.1.1"},
		"rhythmfx":                &edits.RhythmFX{Effect: "autopan", Track: "lead", Name: "drift", Rate: "1/4"},
		"addmodulator":            &edits.AddModulator{SourceKind: "lfo", Name: "drift", Rate: "1/4", Wave: "sine"},
		"editmodulator":           &edits.EditModulator{Operation: "set", Source: "breathing", Field: "rate", Value: "1/2"},
		"modulationroute":         &edits.ModulationRoute{Operation: "add", Source: "drift", Target: "lead.pan", Mode: "add", Depth: "0.2"},
		"placesamplerprint":       &edits.PlaceSamplerPrint{Name: "print", Track: "vox", At: "@9.1.1", Asset: edits.PrintAsset{Path: "print.wav", SHA256: strings.Repeat("c", 64), Frames: 480, RateHz: 48000}},
		"placevocalcomp":          &edits.PlaceVocalComp{Comp: edits.VocalComp{Track: "vox", Tempo: 120000, Segments: []edits.VocalSegment{{Take: "t", Start: 0, End: 3840}}, Asset: "comp"}, Asset: edits.PrintAsset{Path: "comp.wav", SHA256: strings.Repeat("d", 64), Frames: 480, RateHz: 48000}},
	}
	var kinds []string
	for _, kind := range edits.Kinds() {
		// These two constructors are registered only by the registry and
		// invalid-candidate unit tests, not by the production edit package.
		if kind != "probe" && kind != "break" {
			kinds = append(kinds, kind)
		}
	}
	if len(fixtures) != len(kinds) {
		t.Fatalf("%d fixture kinds for %d registered intents", len(fixtures), len(kinds))
	}
	for _, kind := range kinds {
		intent, ok := fixtures[kind]
		if !ok || intent.Kind() != kind {
			t.Fatalf("missing multi-file fixture for %s", kind)
		}
		for _, newline := range []string{"\n", "\r\n"} {
			for _, injected := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%q/host=%v", kind, newline, injected), func(t *testing.T) {
					main := []byte(strings.ReplaceAll(entry, "\n", newline))
					owned := part
					if kind == "setsectionsize" {
						owned += "sampler choir { pack=\"packs/choir/manifest.json\" sha256=\"" + strings.Repeat("a", 64) + "\" root=c4 voices=8 }\n"
					}
					if kind == "recordoverdub" || kind == "editplacementselection" || kind == "edittimelinetime" {
						owned = strings.Replace(part, "song { main*2 other recording }", "arrange { place original lead melody { at = 0ticks length = 7680ticks } }", 1)
					}
					if kind == "consolidateplacements" {
						owned = strings.Replace(part, "song { main*2 other recording }", "arrange {\n  place original lead melody { at = 0ticks length = 3840ticks }\n  place second lead melody { at = 3840ticks length = 3840ticks }\n}", 1)
					}
					if kind == "updatesoundpack" {
						owned = strings.Replace(part, "track keys voice {}", "sampler bench { pack=\"packs/bench/old.json\" sha256=\""+oldPin+"\" root=c4 voices=8 }\ntrack keys bench {}\ntrack pad bench {}", 1)
					}
					other := []byte(strings.ReplaceAll(owned, "\n", newline))
					files := []notation.SourceFile{{Path: "main.cicada", Source: main}, {Path: "part.cicada", Source: other}}
					compiler := multiFileCompiler{path: "main.cicada", files: files}
					input := main
					in := intent
					var want []byte
					if kind == "replacetext" {
						// Whole-buffer saves select their file through Options.Path.
						compiler.path, input = "part.cicada", other
						want = bytes.Replace(other, []byte("Foreign"), []byte("Edited"), 1)
						in = &edits.ReplaceText{Source: string(want)}
					}
					opts := edits.Options{Compiler: compiler, Path: compiler.path, Edition: 2, Sources: files}
					if injected {
						opts.ParseProject = compiler.parse
					}
					if _, err := compiler.Compile(input, nil); err != nil {
						t.Fatalf("invalid generated fixture: %v", err)
					}
					before := bytes.Clone(input)
					filesBefore := make([]notation.SourceFile, len(files))
					for i, file := range files {
						filesBefore[i] = file
						filesBefore[i].Source = bytes.Clone(file.Source)
					}
					env := edits.Envelope{Version: edits.EnvelopeVersion, Intents: []edits.Intent{in}}
					if kind == "updatesoundpack" {
						env.Revision = edits.Revision(input)
					}
					result, err := edits.Apply(input, env, opts)
					if !bytes.Equal(input, before) || !reflect.DeepEqual(files, filesBefore) {
						t.Fatal("intent mutated a supplied source buffer")
					}
					switch kind {
					case "warpclip":
						want := bytes.Replace(other, []byte("clip hit wave {"), []byte(`clip hit wave { warp = "480:600" `), 1)
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || !bytes.Equal(result.Files[0].After, want) {
							t.Fatalf("warp changed more than the clip in its owning file: %v", err)
						}
					case "edittimelinetime":
						want := bytes.Replace(other, []byte("at = 0ticks"), []byte("at = @2.1.1"), 1)
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 ||
							result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || !bytes.Equal(result.Files[0].After, want) {
							t.Fatalf("time edit crossed file ownership: candidate=%v error=%v", result != nil, err)
						}
					case "editplacementselection":
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 ||
							result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) ||
							!bytes.Contains(result.Files[0].After, []byte("place original lead melody { at = 7680ticks length = 7680ticks }")) {
							t.Fatalf("placement selection crossed file ownership: candidate=%v error=%v", result != nil, err)
						}
					case "updatesoundpack":
						want := strings.ReplaceAll(strings.ReplaceAll(owned, "packs/bench/old.json", "packs/bench/new.json"), oldPin, newPin)
						want = strings.ReplaceAll(want, "\n", newline)
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 ||
							result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || string(result.Files[0].After) != want {
							t.Fatalf("batch update must patch its owned sampler once: candidate=%v error=%v", result != nil, err)
						}
					case "togglestep", "setpitch", "togglemodifier", "cyclestep", "setdrumvelocity", "setstep", "setpatternsettings", "setpatternmidifx", "setrange", "resizepattern", "setchord", "setrhythm", "varyrhythm", "revoicechords", "setmidimapping", "editnotes":
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || bytes.Equal(result.Files[0].After, other) {
							t.Fatalf("grid edit did not change only its owning source: kind=%s candidate=%v error=%v", kind, result != nil, err)
						}
					case "recordtake":
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || !bytes.Contains(result.Files[0].After, []byte("bend: 50ct")) {
							t.Fatalf("recording did not edit its owned source: candidate=%v error=%v", result != nil, err)
						}
					case "addinstrument":
						_, comments, _ := bytes.Cut(main, []byte(newline))
						if err != nil || result == nil || len(result.Files) != 0 || !bytes.Contains(result.Source, comments) ||
							!bytes.Contains(result.Source, []byte("instrument hand_voice")) || !bytes.Contains(result.Source, []byte("track handmade hand_voice")) {
							t.Fatalf("custom instrument crossed source ownership: candidate=%v error=%v", result != nil, err)
						}
					case "recordoverdub", "installsamplepack":
						wantEntry, wantPart := "pattern lead-take performance", "place lead-take lead-take lead-take"
						if kind == "installsamplepack" {
							wantEntry, wantPart = "sampler grand", "track keys grand"
						}
						header, comments, _ := bytes.Cut(main, []byte(newline))
						if err != nil || result == nil || !bytes.HasPrefix(result.Source, header) || !bytes.Contains(result.Source, comments) ||
							!bytes.Contains(result.Source, []byte(wantEntry)) || len(result.Files) != 1 ||
							result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) ||
							!bytes.Contains(result.Files[0].After, []byte(wantPart)) {
							t.Fatalf("edit crossed file ownership: kind=%s candidate=%v error=%v", kind, result != nil, err)
						}
					case "setperformednote", "resizeperformance", "setperformedexpression", "drawperformedexpression", "setperformancegroup", "bindperformedgroup", "setsharedexpression":
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || bytes.Equal(result.Files[0].After, other) {
							t.Fatalf("performed edit did not change only its owning source: kind=%s candidate=%v error=%v", kind, result != nil, err)
						}
						var played *edits.Pattern
						for i := range result.Plan.Patterns {
							if result.Plan.Patterns[i].ID == "played" {
								played = &result.Plan.Patterns[i]
								break
							}
						}
						if played == nil || played.Performance == nil {
							t.Fatal("performed edit lost its compiled pattern")
						}
						p := played.Performance
						valid := map[string]bool{
							"setperformednote":        p.Notes[0].Tick == 19 && p.Notes[0].EndTick == 800 && p.Notes[0].Note == 64 && p.Notes[0].Velocity == 101,
							"resizeperformance":       p.LengthTicks == 7680,
							"setperformedexpression":  len(p.Notes[0].Expressions) == 1 && p.Notes[0].Expressions[0].Tick == 123,
							"drawperformedexpression": len(p.Notes[0].Expressions) == 2 && p.Notes[0].Expressions[1].Params.PitchCents == 150,
							"setperformancegroup":     p.Groups[0].Name == "swell",
							"bindperformedgroup":      p.Notes[0].Group == 0,
							"setsharedexpression":     p.Groups[0].Points[0].Value.Pressure == .7,
						}
						if !valid[kind] {
							t.Fatal("performed edit changed its meaning", kind, p)
						}
					case "setsectionsize", "pickchords", "developmotif", "shapetouch", "singsyllables":
						want := map[string]string{"setsectionsize": "voices=14 players = 6", "pickchords": "note 64 at=15ticks", "developmotif": "note 67 at=17ticks", "shapetouch": "velocity=71", "singsyllables": "bend=-17ct"}
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || !bytes.Contains(result.Files[0].After, []byte(want[kind])) {
							t.Fatalf("%s did not change its phrase in part.cicada: %v", kind, err)
						}
					case "shapeperformancepitch":
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || !bytes.Contains(result.Files[0].After, []byte("note 72 at=17ticks length=703ticks velocity=82")) {
							t.Fatalf("pitch shaping did not edit its owning source: candidate=%v error=%v", result != nil, err)
						}
					case "applygroove":
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || !bytes.Contains(result.Files[0].After, []byte("note 60 at=0ticks length=703ticks velocity=79")) {
							t.Fatalf("groove did not edit its owning source: candidate=%v error=%v", result != nil, err)
						}
					case "scaleperformance":
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || !bytes.Contains(result.Files[0].After, []byte("note 60 at=34ticks length=1406ticks velocity=82")) {
							t.Fatalf("time scaling did not edit its owning source: candidate=%v error=%v", result != nil, err)
						}
					case "bindscene", "selecttake", "createpattern", "setscenesetting", "removescenesetting":
						replacements := map[string][2]string{
							"bindscene":          {"lead=melody", "lead=empty"},
							"selecttake":         {"vox=off", "vox=selected-clip"},
							"createpattern":      {"keys=keys-line", "keys=new-phrase"},
							"setscenesetting":    {"lead.cutoff=700Hz", "lead.cutoff=900Hz"},
							"removescenesetting": {"lead.cutoff=700Hz", ""},
						}
						change := replacements[kind]
						wantPart := strings.Replace(string(other), change[0], change[1], 1)
						if err != nil || result == nil || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || string(result.Files[0].After) != wantPart {
							t.Fatalf("scene edit changed the wrong source or surrounding bytes: kind=%s result=%v error=%v", kind, result != nil, err)
						}
						if kind == "selecttake" || kind == "createpattern" {
							if !bytes.HasPrefix(result.Source, main) {
								t.Fatal("new declarations rewrote the entry source")
							}
						} else if !bytes.Equal(result.Source, main) {
							t.Fatal("scene-only edit changed entry source bytes")
						}
					case "publishrecorded":
						wantPart := strings.Replace(string(other), scene, strings.TrimSuffix(scene, "}")+newline+"  captured_track = captured_taps"+newline+"}", 1)
						if err != nil || result == nil || !bytes.HasPrefix(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || string(result.Files[0].After) != wantPart {
							t.Fatalf("publication did not edit the owning scene file: candidate=%v error=%v", result != nil, err)
						}
						bound := false
						for _, track := range result.Plan.Tracks {
							for _, slot := range track.Slots {
								bound = bound || track.ID == "captured_track" && slot != nil && *slot == "captured_taps"
							}
						}
						if !bound {
							t.Fatal("published track has no compiled scene binding")
						}

					case "setautomationpoint", "spliceautomationlane":
						if err != nil || result == nil || !bytes.HasPrefix(result.Source, main) || len(result.Files) != 0 || !bytes.Contains(result.Source, []byte("automate lead.level")) {
							t.Fatalf("new entry automation changed a referenced declaration: %v %v", result != nil, err)
						}
					case "masterpolish":
						header, comments, _ := bytes.Cut(main, []byte(newline))
						if err != nil || result == nil || len(result.Files) != 0 || !bytes.HasPrefix(result.Source, header) || !bytes.Contains(result.Source, bytes.TrimSpace(comments)) || !bytes.Contains(result.Source, []byte("finish_bands -> finish_exciter -> finish_width")) {
							t.Fatalf("master chain changed another file: %v %v", result != nil, err)
						}
					case "addmodulator", "rhythmfx":
						if err != nil || result == nil || !bytes.HasPrefix(result.Source, main) || len(result.Files) != 0 || !bytes.Contains(result.Source, []byte("lfo drift")) {
							t.Fatalf("new source changed another file: %v %v", result != nil, err)
						}
					case "editmodulator":
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Contains(result.Files[0].After, []byte("lfo breathing { rate=1/2 }")) {
							t.Fatalf("source edit did not change its owning file: candidate=%v error=%v", result != nil, err)
						}
					case "placevocalcomp":
						if err != nil || result == nil || !bytes.HasPrefix(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || !bytes.Contains(result.Files[0].After, []byte("automate lead.cutoff")) || !bytes.Contains(result.Files[0].After, []byte("place vocal-vox")) {
							t.Fatalf("vocal conversion lost owning source or scene control: %v %v", result != nil, err)
						}
					case "consolidateplacements":
						header, comments, _ := bytes.Cut(main, []byte(newline))
						if err != nil || result == nil || !bytes.HasPrefix(result.Source, header) || !bytes.Contains(result.Source, comments) ||
							!bytes.Contains(result.Source, []byte("pattern merged")) || len(result.Files) != 1 ||
							result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) ||
							!bytes.Contains(result.Files[0].After, []byte("place original lead merged")) {
							t.Fatalf("consolidate crossed file ownership: candidate=%v error=%v", result != nil, err)
						}
					case "deletetrack", "settrackvoice", "duplicatescene", "deletescene", "deletepattern", "rename", "renameentity":
						// Structural intents edit the file that declares and uses
						// the entity, staged beside the unchanged entry.
						if err != nil || result == nil || !bytes.Equal(result.Source, main) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" || !bytes.Equal(result.Files[0].Before, other) || bytes.Equal(result.Files[0].After, other) {
							t.Fatalf("structural edit did not change only its owning source: kind=%s candidate=%v error=%v", kind, result != nil, err)
						}
					case "replacetext":
						if err != nil || result == nil || !bytes.Equal(result.Source, want) || len(result.Files) != 0 {
							t.Fatalf("buffer save did not edit the selected owning file: candidate=%v error=%v", result != nil, err)
						}
					default:
						if err == nil || result != nil {
							t.Fatalf("foreign target must be refused without a candidate: candidate=%v error=%v", result != nil, err)
						}
					}
				})
			}
		}
	}
}
