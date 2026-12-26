package edit_test

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
)

func transientSplits(placement string, count int, linked bool) edits.Envelope {
	env := edits.Envelope{Version: edits.EnvelopeVersion}
	for i := count; i > 0; i-- {
		env.Intents = append(env.Intents, &edits.SplitClip{Entity: edits.EntityID("placement:" + placement), AtTick: int64(14 * i), Linked: linked})
	}
	return env
}

func transientSource(t testing.TB, s string) []byte {
	t.Helper()
	res, err := edits.Apply([]byte(s), edits.Envelope{
		Version: edits.EnvelopeVersion, Intents: []edits.Intent{&edits.WarpClip{Entity: "clip:voice", Link: []string{"room"}, Map: "16500:25800,475200:600000"}},
	}, edits.Options{Compiler: meterCompiler{}, Edition: 2})
	if err != nil {
		t.Fatal(err)
	}
	return res.Source
}

func TestTransientSplitsMatchIndividualEdits(t *testing.T) {
	for _, linked := range []bool{true, false} {
		t.Run(fmt.Sprintf("linked=%t", linked), func(t *testing.T) {
			s := groupedIntentSource()
			s = strings.Replace(s, "length = 1bar }", "length = 1bar gain = -3dB }", 1)
			s = strings.Replace(s, "arrange {", "arrange {\n  // Keep take-2, ambient-3 and take-12 reserved.", 1)
			source := transientSource(t, strings.ReplaceAll(s, "\n", "\r\n"))
			env := transientSplits("take", 15, linked)
			opts := edits.Options{Compiler: meterCompiler{}, Edition: 2}
			batch, err := edits.Apply(source, env, opts)
			if err != nil {
				t.Fatal(err)
			}
			want := source
			var final *edits.Result
			for i, intent := range env.Intents {
				final, err = edits.Apply(want, edits.Envelope{Version: edits.EnvelopeVersion, Intents: []edits.Intent{intent}}, opts)
				if err != nil {
					t.Fatal(err)
				}
				if batch.Labels[i] != final.Label || !reflect.DeepEqual(batch.Warnings[i], final.Warnings[0]) {
					t.Fatalf("cut %d lost its label or warning", i)
				}
				want = final.Source
			}
			if !bytes.Equal(batch.Source, want) || !reflect.DeepEqual(batch.Response, final.Response) || batch.Label != final.Label {
				t.Fatalf("different split result\ngot %s %v\nwant %s %v", batch.Source, batch.Response, want, final.Response)
			}
			assertOneUndo(t, string(source), batch)
		})
	}
}

func TestTransientSplitsBoundaries(t *testing.T) {
	source := transientSource(t, groupedIntentSource())
	for _, tc := range []struct {
		name, part string
		tick       int64
		linked     bool
		reason     string
	}{
		{"fade in", "take", 5, true, "fade-in"},
		{"start", "take", 0, true, "outside the placement"},
		{"equal", "take", 14, true, "outside the placement"},
		{"ascending", "take", 48, true, "outside the placement"},
		{"different entity", "ambient", 45, true, "outside the placement"},
		{"different link", "take", 5, false, "fade-in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := transientSplits("take", 7, true)
			env.Intents = append(env.Intents, &edits.SplitClip{Entity: edits.EntityID("placement:" + tc.part), AtTick: tc.tick, Linked: tc.linked})
			result, err := edits.Apply(source, env, edits.Options{Compiler: meterCompiler{}, Edition: 2})
			var refused *edits.IntentError
			if result != nil || !errors.As(err, &refused) || refused.Index != 7 || refused.Kind != "splitclip" || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("expected %q on cut 8 with no partial result, got %v (%v)", tc.reason, err, refused)
			}
		})
	}
}

func TestTransientSplitsOwnFileAndContinue(t *testing.T) {
	// The placement file has its own line endings. A move after the cut
	// sequence must see the new placement and keep its own batch label.
	src := groupedIntentSource()
	src = strings.Replace(src, "at = @1.1.1 length = 1bar", "at = @1.1.1\n    length = 1bar\n    offset = 256frames", 1)
	src = strings.Replace(src, "at = 0ticks length = 1bar", "at = 0ticks length = 1bar offset = 256frames", 1)
	score := transientSource(t, src)
	at := bytes.Index(score, []byte("arrange {"))
	main := score[:at]
	part := bytes.ReplaceAll(score[at:], []byte("\n"), []byte("\r\n"))
	compiler := multiFileCompiler{path: "main.cicada", files: []notation.SourceFile{{Path: "main.cicada", Source: main}, {Path: "tracks.cicada", Source: part}}}
	opts := edits.Options{Path: compiler.path, Sources: compiler.files, Compiler: compiler, Edition: 2, ParseProject: compiler.parse}
	env := transientSplits("take", 12, true)
	env.Intents = append(env.Intents, &edits.MoveClip{Entity: "placement:take-2", AtTick: 15360})
	r, err := edits.Apply(main, env, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.Source, main) || len(r.Files) != 1 || r.Files[0].Path != "tracks.cicada" || !bytes.Equal(r.Files[0].Before, part) {
		t.Fatal("split touched the wrong file")
	}
	got := r.Files[0].After
	if bytes.Contains(bytes.ReplaceAll(got, []byte("\r\n"), nil), []byte("\n")) || bytes.Count(got, []byte("offset = 606frames")) != 2 || !bytes.Contains(got, []byte("place take-2 vox voice { at = @5.1.1")) {
		t.Fatal(string(got))
	}
	if len(r.Labels) != 13 || len(r.Warnings) != 13 || !strings.Contains(r.Labels[12], "moved") || r.Label != r.Labels[12] {
		t.Fatal(r.Labels)
	}
}

// A full page from clip transients. Include the compiler and final plan
// in the measured operation, as Studio and the agent apply both need them.
func BenchmarkTransientSplits(b *testing.B) {
	source := transientSource(b, groupedIntentSource())
	opts := edits.Options{Compiler: meterCompiler{}, Edition: 2}
	for _, n := range []int{1, 16, 64, 256} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			env := transientSplits("take", n, true)
			b.ReportAllocs()
			for b.Loop() {
				result, err := edits.Apply(source, env, opts)
				if err != nil {
					b.Fatal(err)
				}
				if len(result.Labels) != n || len(result.Plan.Placements) != 5+2*n {
					b.Fatalf("incomplete edit of %d cuts", n)
				}
			}
		})
	}
}
