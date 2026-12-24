package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/project"
)

func TestStudioCompilerRechecksAudioWithUnchangedScore(t *testing.T) {
	dir := t.TempDir()
	asset := filepath.Join(dir, "demo.wav")
	audio := recording.EncodeWAV(make([]float32, 48000), 48000)
	source := []byte(fmt.Sprintf(`cicada 2
track vox audio {}
asset demo "demo.wav" { sha256="%x" format=wav frames=48000 rate=48000Hz channels=1 }
clip voice demo { start=0frames end=48000frames gain=-3dB fade_in=240frames }
arrange { place start vox voice { at=0ticks length=3840ticks } }
`, sha256.Sum256(audio)))
	compiler := &studioCompiler{path: filepath.Join(dir, "main.cicada")}
	if err := os.WriteFile(asset, audio, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(compiler.path, source, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.Compile(source, nil); err != nil {
		t.Fatal(err)
	}
	audio[len(audio)-1] ^= 1
	if err := os.WriteFile(asset, audio, 0o600); err != nil {
		t.Fatal(err)
	}
	if compiler.compiled(source, nil) != nil {
		t.Fatal("commit would reuse a project with an unchecked audio file")
	}
	if _, err := compiler.Compile(source, nil); err == nil {
		t.Fatal("changed audio reused the previous plan")
	}
}

func TestStudioCompilerReusesOnlyExactInputs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cicada")
	source := []byte("track bass acid {}\npattern pulse acid { c2 }\nscene main { bass=pulse }\nsong { main }\n")
	if err := os.WriteFile(path, source, 0o644); err != nil {
		t.Fatal(err)
	}
	previous := studioCompile
	defer func() { studioCompile = previous }()
	calls := 0
	studioCompile = func(state *project.State) (*project.Project, error) {
		calls++
		return previous(state)
	}
	compiler := &studioCompiler{path: path}
	if _, err := compiler.Compile(source, nil); err != nil {
		t.Fatal(err)
	}
	first := compiler.compiled(source, nil)
	if first == nil || compiler.compiled(source, nil) != first || calls != 1 {
		t.Fatal("commit did not reuse the validated candidate")
	}
	if _, err := compiler.Compile([]byte("invalid"), nil); err == nil {
		t.Fatal("invalid candidate reused the previous plan")
	}
	if compiler.compiled(source, nil) != first || compiler.compiled([]byte("invalid"), nil) != nil || calls != 2 {
		t.Fatal("refused candidate changed the retained compile")
	}
	if _, err := compiler.Compile(source, map[string][]byte{"other": []byte("changed")}); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || compiler.compiled(source, nil) != nil {
		t.Fatalf("auxiliary input did not invalidate the plan: %d calls", calls)
	}
}
