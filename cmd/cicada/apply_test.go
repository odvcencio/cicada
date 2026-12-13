package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
)

func applyFixture(t *testing.T) (string, string, []byte) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := newProject("score", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	path, err := filepath.Abs("score/main.cicada")
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	intents := filepath.Join(filepath.Dir(path), "intents.json")
	writeApplyEnvelope(t, intents, edits.Envelope{Version: 1, Intents: []edits.Intent{&edits.SetPatternSettings{Entity: "pattern:pulse", Swing100: 5500, Gate: 55}}})
	return path, intents, before
}

func writeApplyEnvelope(t *testing.T, path string, env edits.Envelope) {
	t.Helper()
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func captureApply(t *testing.T, args ...string) (string, error) {
	t.Helper()
	// Snapshot the envelope before completing it: restoring its bytes
	// after a refusal that never began a publication (or a dry run)
	// keeps a bare-envelope snapshot exact -- the completed fields were
	// this call's transport, not a write.
	var savedEnvelope []byte
	var savedInfo os.FileInfo
	var envelopePath string
	if pos := cic24c1Positionals(args); len(pos) >= 2 && !cic24c1Contains(args, "--undo") && !cic24c1Contains(args, "--redo") {
		envelopePath = pos[1]
		savedEnvelope, _ = os.ReadFile(envelopePath)
		savedInfo, _ = os.Stat(envelopePath)
	}
	args = cic24c1AutofillArgs(t, args)
	restoreEnvelope := func(err error) {
		if savedEnvelope == nil || envelopePath == "" {
			return
		}
		writeBack := func() {
			_ = os.WriteFile(envelopePath, savedEnvelope, 0o644)
			if savedInfo != nil {
				_ = os.Chtimes(envelopePath, savedInfo.ModTime(), savedInfo.ModTime())
			}
		}
		dryRun := bytes.Contains(savedEnvelope, []byte(`"dryrun":true`))
		var failure *applyFailure
		if err != nil && errors.As(err, &failure) && failure.stage != "write" && failure.stage != "recovered" {
			writeBack()
			return
		}
		if dryRun {
			writeBack()
		}
	}
	file, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	previous := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = previous }()
	err = applyCommand(args)
	restoreEnvelope(err)
	if _, seekErr := file.Seek(0, 0); seekErr != nil {
		t.Fatal(seekErr)
	}
	data, readErr := os.ReadFile(file.Name())
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(data), err
}

func TestApplyDiffWriteAndStudioParity(t *testing.T) {
	isolateState(t)
	path, intents, before := applyFixture(t)
	files := noopFiles(t, filepath.Dir(path))
	diff, err := captureApply(t, path, intents)
	if err != nil || !strings.Contains(diff, "--- a/main.cicada\n+++ b/main.cicada\n@@") || !strings.Contains(diff, "swing = 55%") || !reflect.DeepEqual(files, noopFiles(t, filepath.Dir(path))) {
		t.Fatalf("diff-only apply: %q %v", diff, err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	envData, _ := os.ReadFile(intents)
	var env edits.Envelope
	if err := json.Unmarshal(envData, &env); err != nil {
		t.Fatal(err)
	}
	env.Revision = edits.Revision(before)
	r := studioIntentWithProjectReceipt(t, s.domainRoutes(), path, env)
	want := assertProposalResponseMatchesDisk(t, path, r)
	if err := os.WriteFile(path, before, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(editlog.Path(path)); err != nil {
		t.Fatal(err)
	}
	gotDiff, err := captureApply(t, path, intents, "--write", "--author", "tester", "--session", "cli-test")
	got, _ := os.ReadFile(path)
	if err != nil || gotDiff != diff || !bytes.Equal(got, want) {
		t.Fatalf("write differs from Studio: %v %q", err, gotDiff)
	}
	records, skipped, err := editlog.ReadLog(editlog.Path(path))
	if err != nil || skipped != 0 || len(records) != 1 || records[0].Author != "tester" || records[0].Session != "cli-test" || len(records[0].Intents) != 1 || records[0].Parent != edits.Revision(before) || records[0].Revision != edits.Revision(want) {
		t.Fatalf("CLI log: %+v %v", records, err)
	}
	files = noopFiles(t, filepath.Dir(path))
	if diff, err := captureApply(t, path, intents, "--write"); err != nil || diff != "" || !reflect.DeepEqual(files, noopFiles(t, filepath.Dir(path))) {
		t.Fatalf("no-op apply: %q %v", diff, err)
	}
	env.Revision = edits.Revision(before)
	writeApplyEnvelope(t, intents, env)
	files = noopFiles(t, filepath.Dir(path))
	_, err = captureApply(t, path, intents, "--write")
	wantError := "score changed; intents target revision " + env.Revision + ", file is at " + edits.Revision(want)
	if err == nil || err.Error() != wantError || !reflect.DeepEqual(files, noopFiles(t, filepath.Dir(path))) {
		t.Fatalf("stale revision: %v", err)
	}
}

func TestApplyWritePreservesSymlinkTargets(t *testing.T) {
	for _, kind := range []string{"absolute", "relative", "outside-project", "project-directory"} {
		t.Run(kind, func(t *testing.T) {
			isolateState(t)
			path, intents, before := applyFixture(t)
			// An alias outside the project is a loose score, so its authored
			// edition must be sufficient without the target's manifest.
			before = append([]byte("cicada 2\n\n"), before...)
			if err := os.WriteFile(path, before, 0644); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(filepath.Dir(path), "linked.cicada")
			target := path
			if kind == "relative" {
				target = filepath.Base(path)
			}
			if kind == "outside-project" {
				link = filepath.Join(filepath.Dir(filepath.Dir(path)), "linked.cicada")
			}
			entry := link
			if kind == "project-directory" {
				link = filepath.Join(filepath.Dir(filepath.Dir(path)), "linked-project")
				target = filepath.Dir(path)
				entry = filepath.Join(link, filepath.Base(path))
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			after := append(bytes.Clone(before), []byte("// applied through link\n")...)
			writeApplyEnvelope(t, intents, edits.Envelope{Version: 1, Revision: edits.Revision(before), Intents: []edits.Intent{&edits.ReplaceText{Source: string(after)}}})
			diff, err := captureApply(t, entry, intents, "--write")
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.Readlink(link); err != nil || got != target {
				t.Errorf("link replaced: target=%q err=%v", got, err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, after) {
				t.Errorf("target not edited: %q %v", got, err)
			}
			if !strings.Contains(diff, "--- a/"+filepath.Base(entry)+"\n+++ b/"+filepath.Base(entry)+"\n") {
				t.Errorf("diff does not name declared score: %q", diff)
			}
			records, _, err := editlog.ReadLog(editlog.Path(entry))
			if err != nil || len(records) != 1 || records[0].Revision != edits.Revision(after) {
				t.Errorf("target log: %+v %v", records, err)
			}
		})
	}
}

func TestApplyDefaultAuthorAndInvalidIntents(t *testing.T) {
	path, intents, before := applyFixture(t)
	if _, err := captureApply(t, "--write", path, intents); err != nil {
		t.Fatal(err)
	}
	records, _, err := editlog.ReadLog(editlog.Path(path))
	if err != nil || len(records) != 1 || records[0].Author != "cli" {
		t.Fatalf("default author: %+v %v", records, err)
	}
	writeApplyEnvelope(t, intents, edits.Envelope{Version: 1, Intents: []edits.Intent{&edits.ReplaceText{Source: "???"}}})
	files := noopFiles(t, filepath.Dir(path))
	_, err = captureApply(t, path, intents, "--write")
	if err == nil || !strings.Contains(err.Error(), "CICADA-SYNTAX") || !reflect.DeepEqual(files, noopFiles(t, filepath.Dir(path))) {
		t.Fatalf("invalid compiler text: %v", err)
	}
	for _, args := range [][]string{{}, {path}, {path, intents, "--unknown"}, {path, intents, "--author"}, {path, intents, "--session"}, {path, intents, "extra"}} {
		if _, err := captureApply(t, args...); err == nil {
			t.Fatalf("invalid args accepted: %v", args)
		}
	}
	writeApplyEnvelope(t, intents, edits.Envelope{Version: 1, DryRun: true, Intents: []edits.Intent{&edits.ReplaceText{Source: string(before)}}})
	files = noopFiles(t, filepath.Dir(path))
	if diff, err := captureApply(t, path, intents, "--write"); err != nil || diff == "" || !reflect.DeepEqual(files, noopFiles(t, filepath.Dir(path))) {
		t.Fatalf("envelope dry run wrote: %q %v", diff, err)
	}
}

func TestApplyRefusesConcurrentSaveAtExchange(t *testing.T) {
	path, intents, before := applyFixture(t)
	external := append(bytes.Clone(before), []byte("// concurrent save\n")...)
	var diff bytes.Buffer
	err := applyCommandWithHooks(cic24c1AutofillArgs(t, []string{path, intents, "--write"}), &diff, func() {
		if err := os.WriteFile(path, external, 0644); err != nil {
			t.Fatal(err)
		}
	})
	got, _ := os.ReadFile(path)
	if err == nil || !bytes.Equal(got, external) {
		t.Fatalf("concurrent save overwritten: %v", err)
	}
	if records, _, err := editlog.ReadLog(editlog.Path(path)); err != nil || len(records) != 0 {
		t.Fatalf("failed write logged: %+v %v", records, err)
	}
}

func TestApplyAuxiliaryUpgradeDryRunAndWrite(t *testing.T) {
	isolateState(t)
	path := studioTestPath(t, studioScore)
	manifest := filepath.Join(filepath.Dir(path), "cicada.mod")
	if err := os.WriteFile(manifest, []byte("project cli\ncicada 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	intents := filepath.Join(filepath.Dir(path), "intents.json")
	writeApplyEnvelope(t, intents, edits.Envelope{Version: 1, Intents: []edits.Intent{&edits.SetParam{Entity: "param:bass.level", Value: json.RawMessage(`-3`), ConfirmUpgrade: true}, &edits.SetParam{Entity: "param:bass.pan", Value: json.RawMessage(`0.25`)}}})
	files := noopFiles(t, filepath.Dir(path))
	if diff, err := captureApply(t, path, intents); err != nil || !strings.Contains(diff, "cicada.mod") || !reflect.DeepEqual(files, noopFiles(t, filepath.Dir(path))) {
		t.Fatalf("upgrade dry run: %q %v", diff, err)
	}
	if _, err := captureApply(t, path, intents, "--write"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(manifest); string(got) != "project cli\ncicada 2\n" {
		t.Fatalf("manifest: %q", got)
	}
	if info, _ := os.Stat(manifest); info.Mode().Perm() != 0600 {
		t.Fatal("manifest mode changed")
	}
}

func TestApplyConvertSongPreservesTemplateAndSeededPasses(t *testing.T) {
	path, intents, template := applyFixture(t)
	writeApplyEnvelope(t, intents, edits.Envelope{Version: 1, Intents: []edits.Intent{&edits.ConvertSongToArrange{}}})
	out, err := captureApply(t, path, intents, "--write")
	if err != nil || !strings.Contains(out, "+  place main-1-bass bass pulse {") {
		t.Fatalf("template: %v\n%s", err, out)
	}
	// The project manifest declares edition 2, so no header is added. The break
	// scene stops the drums, so they are one 4-bar placement; the bass and the
	// chords bind the same patterns in both scenes, so each is one 8-bar placement.
	converted, _ := os.ReadFile(path)
	want := string(template)[:strings.Index(string(template), "song {")] + ("arrange {\n  place main-1-drums drums beat {\n    at = @1.1.1 length = 4bars phase = song\n  }\n  place main-1-bass bass pulse {\n    at = @1.1.1 length = 8bars phase = song\n  }\n  place main-1-chords chords progression {\n    at = @1.1.1 length = 8bars phase = song\n  }\n}\n")
	if string(converted) != want {
		t.Fatalf("converted:\n%s\nwant:\n%s", converted, want)
	}
	// The second pattern enters on a later pass. The real render guard checks both chance and humanization.
	if err := os.WriteFile(path, []byte(strings.Replace(string(template), "scene break {\n  drums = stop\n  bass = pulse\n", "scene break {\n  drums = stop\n  bass = lively\n", 1)+"\npattern lively {\n  humanize = 7\n  1?50 . 5?50 1?50 1?50 . 5?50 1?50 1?50 . 5?50 1?50 1?50 . 5?50 1?50\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeApplyEnvelope(t, intents, edits.Envelope{Version: 1, Intents: []edits.Intent{&edits.ConvertSongToArrange{}}})
	if _, err := captureApply(t, path, intents, "--write"); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(after), "at = @5.1.1 length = 4bars phase = song") || !strings.Contains(string(after), "humanize = 7") {
		t.Fatalf("lost the second scene's seeded pass: %v\n%s", err, after)
	}
}

// The intents that replaced the last direct Studio writers are plain JSON for
// `cicada apply`, and --write records them in the edit log.
func TestApplyAcceptsArrangementAndAutomationPointIntents(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "main.cicada")
	source := "cicada 2\ntempo 120\ntrack bass acid { cutoff=700Hz }\npattern riff acid steps=4 { 1 . 5 . }\narrange {\n  place a bass riff { at = @1.1.1 length = 4bars }\n  marker m { at = @3.1.1 }\n}\nautomate bass.cutoff {\n  @1.1.1 400Hz\n}\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	intents := filepath.Join(dir, "intents.json")
	envelope := `{"version":1,"intents":[
		{"kind":"updateplacement","entity":"placement:a","settings":{"length":"6bars"}},
		{"kind":"addmarker","name":"end","settings":{"at":"@7.1.1"}},
		{"kind":"setautomationpoint","entity":"param:bass.cutoff","at":"@3.1.1","value":"1.2kHz","shape":"smooth"}]}`
	if err := os.WriteFile(intents, []byte(envelope), 0o600); err != nil {
		t.Fatal(err)
	}
	diff, err := captureApply(t, path, intents)
	for _, want := range []string{"length = 6bars", "marker end { at = @7.1.1 }", "@3.1.1 1200Hz smooth"} {
		if err != nil || !strings.Contains(diff, want) {
			t.Fatalf("diff lacks %q: %v\n%s", want, err, diff)
		}
	}
	if _, err := captureApply(t, path, intents, "--write"); err != nil {
		t.Fatal(err)
	}
	records, _, err := editlog.ReadLog(editlog.Path(path))
	if err != nil || len(records) != 1 || len(records[0].Intents) != 3 {
		t.Fatalf("%+v %v", records, err)
	}
}
