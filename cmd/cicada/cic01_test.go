package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// cic01NewSongCode reads the refusal code from either document shape
// mcpNewSong returns: jsonErrorDocument on refusal, newSongDocument on success.
func cic01NewSongCode(doc any) string {
	switch d := doc.(type) {
	case jsonErrorDocument:
		return d.Error.Code
	case newSongDocument:
		if d.Error != nil {
			return d.Error.Code
		}
	}
	return ""
}

// cic01: a --cpuprofile destination must never alias a command input or
// output, and must be fresh. Every refusal preserves the existing bytes.

func TestCIC01CPUProfileRefusesAliasesAndExisting(t *testing.T) {
	defer func() { stopCPUProfile = func() {} }()
	dir := t.TempDir()
	sentinel := []byte("cicada 2\ntitle \"keep me\"\n")
	writeSentinel := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, sentinel, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	assertKept := func(p string) {
		t.Helper()
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if string(got) != string(sentinel) {
			t.Fatalf("%s changed:\n%q\nwant %q", p, got, sentinel)
		}
	}

	song := writeSentinel("main.cicada")

	// Identical path: check main.cicada --cpuprofile main.cicada.
	if _, err := startCPUProfileFlag([]string{"cicada", "check", song, "--cpuprofile", song}); err == nil {
		t.Fatal("cpuprofile aliasing the checked score: want an error")
	}
	assertKept(song)

	// Same file through a redundant path.
	dotted := filepath.Join(dir, "sub", "..", "main.cicada")
	if _, err := startCPUProfileFlag([]string{"cicada", "check", dotted, "--cpuprofile", song}); err == nil {
		t.Fatal("cpuprofile aliasing the score through ..: want an error")
	}
	assertKept(song)

	// Hard link to the score.
	hard := filepath.Join(dir, "hard.prof")
	if err := os.Link(song, hard); err != nil {
		t.Fatal(err)
	}
	if _, err := startCPUProfileFlag([]string{"cicada", "check", song, "--cpuprofile", hard}); err == nil {
		t.Fatal("cpuprofile hard-linked to the score: want an error")
	}
	assertKept(song)
	assertKept(hard)

	// Symlink to the score.
	link := filepath.Join(dir, "link.prof")
	if err := os.Symlink(song, link); err != nil {
		t.Fatal(err)
	}
	if _, err := startCPUProfileFlag([]string{"cicada", "check", song, "--cpuprofile", link}); err == nil {
		t.Fatal("cpuprofile symlinked to the score: want an error")
	}
	assertKept(song)

	// Score reached through a symlinked directory.
	linkDir := filepath.Join(dir, "linkdir")
	if err := os.Symlink(dir, linkDir); err != nil {
		t.Fatal(err)
	}
	viaDir := filepath.Join(linkDir, "main.cicada")
	if _, err := startCPUProfileFlag([]string{"cicada", "check", viaDir, "--cpuprofile", song}); err == nil {
		t.Fatal("cpuprofile aliasing the score through a directory symlink: want an error")
	}
	assertKept(song)

	// A not-yet-existing render output named as the profile.
	out := filepath.Join(dir, "out.wav")
	if _, err := startCPUProfileFlag([]string{"cicada", "render", song, "-o", out, "--cpuprofile", out}); err == nil {
		t.Fatal("cpuprofile aliasing the render output: want an error")
	}
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("render output was created by the refusal: %v", err)
	}
	assertKept(song)

	// An existing destination that is not a command path at all.
	existing := writeSentinel("old.prof")
	if _, err := startCPUProfileFlag([]string{"cicada", "check", song, "--cpuprofile", existing}); err == nil {
		t.Fatal("cpuprofile to an existing file: want an error")
	}
	assertKept(existing)
	assertKept(song)
}

func TestCIC01CPUProfileSecondStartRemovesOwnedFile(t *testing.T) {
	defer func() { stopCPUProfile = func() {} }()
	dir := t.TempDir()
	first := filepath.Join(dir, "first.prof")
	second := filepath.Join(dir, "second.prof")
	if _, err := startCPUProfileFlag([]string{"cicada", "check", "song.cicada", "--cpuprofile", first}); err != nil {
		t.Fatal(err)
	}
	// Profiling is already running, so the second start fails; the file it
	// exclusively created must be removed again, not left behind empty.
	if _, err := startCPUProfileFlag([]string{"cicada", "check", "song.cicada", "--cpuprofile", second}); err == nil {
		t.Fatal("second cpuprofile start: want an error")
	}
	stopCPUProfile()
	stopCPUProfile = func() {}
	if _, err := os.Lstat(second); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed profile destination left behind: %v", err)
	}
	if info, err := os.Stat(first); err != nil || info.Size() == 0 {
		t.Fatalf("first profile not written: %v %v", info, err)
	}
}

// cic01: two concurrent new_song calls for one destination produce exactly
// one success; the file on disk is the winner's, posted whole.

func TestCIC01MCPNewSongConcurrentCreators(t *testing.T) {
	inTempWorkingDirectory(t)

	const creators = 8
	start := make(chan struct{})
	results := make(chan struct {
		title string
		isErr bool
		code  string
	}, creators)
	var wg sync.WaitGroup
	for i := range creators {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			title := fmt.Sprintf("Creator %d", i)
			doc, isErr := mcpNewSong([]byte(fmt.Sprintf(`{"path":"race.cicada","title":%q}`, title)))
			code := cic01NewSongCode(doc)
			results <- struct {
				title string
				isErr bool
				code  string
			}{title, isErr, code}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	winner := ""
	successes := 0
	for r := range results {
		if !r.isErr {
			successes++
			winner = r.title
			continue
		}
		if r.code != "destination_exists" {
			t.Fatalf("losing creator %q: code %q, want destination_exists", r.title, r.code)
		}
	}
	if successes != 1 {
		t.Fatalf("%d creators succeeded, want exactly 1", successes)
	}
	data, err := os.ReadFile("race.cicada")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), fmt.Sprintf("title %q", winner)) {
		t.Fatalf("file is not the winner %q's score:\n%s", winner, data)
	}
}

// cic01: a write that fails after the exclusive create removes the owned,
// incomplete file; a pre-existing file is never touched.

func TestCIC01MCPNewSongCleansUpFailedWrite(t *testing.T) {
	inTempWorkingDirectory(t)
	restore := newSongWriteAll
	newSongWriteAll = func(f *os.File, b []byte) error { return errors.New("disk full") }
	defer func() { newSongWriteAll = restore }()

	doc, isErr := mcpNewSong([]byte(`{"path":"broken.cicada","title":"Broken"}`))
	if !isErr {
		t.Fatalf("failing write: isError=false doc=%v", doc)
	}
	if code := cic01NewSongCode(doc); code != "write" {
		t.Fatalf("failing write: code %q doc=%v, want write", code, doc)
	}
	if _, err := os.Lstat("broken.cicada"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete file left behind: %v", err)
	}

	sentinel := []byte("precious\n")
	if err := os.WriteFile("kept.cicada", sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	doc, isErr = mcpNewSong([]byte(`{"path":"kept.cicada","title":"Other"}`))
	if !isErr {
		t.Fatalf("existing destination: isError=false doc=%v", doc)
	}
	if code := cic01NewSongCode(doc); code != "destination_exists" {
		t.Fatalf("existing destination: code %q doc=%v, want destination_exists", code, doc)
	}
	got, err := os.ReadFile("kept.cicada")
	if err != nil || string(got) != string(sentinel) {
		t.Fatalf("existing destination changed: %q %v", got, err)
	}
}
