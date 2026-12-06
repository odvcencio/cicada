package recoveryprune

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

func verify(data []byte) string { return "rev:" + string(data) }

// pair writes a recovery file and receipt aged by age.
func pair(t *testing.T, dir, name, receipt string, age time.Duration) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(name), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
		t.Fatal(err)
	}
	if receipt != "" {
		if err := os.WriteFile(path+".revision", []byte(receipt), 0600); err != nil {
			t.Fatal(err)
		}
		// The receipt is written when the file is displaced, so age it too.
		if err := os.Chtimes(path+".revision", now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
}

func names(t *testing.T, dir string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, e := range entries {
		out[e.Name()] = true
	}
	return out
}

func TestPruneKeepsNewest32(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 100; i++ {
		name := fmt.Sprintf("p-%03d", i)
		pair(t, dir, name, verify([]byte(name)), time.Hour+time.Duration(i)*time.Minute)
	}
	removed, err := Prune(dir, "p-", 32, 15*time.Minute, now, verify)
	if err != nil || removed != 68 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	got := names(t, dir)
	if len(got) != 64 {
		t.Fatalf("%d entries remain", len(got))
	}
	// Index 0 is newest; indices 0..31 stay.
	for i := 0; i < 100; i++ {
		name := fmt.Sprintf("p-%03d", i)
		if want := i < 32; got[name] != want || got[name+".revision"] != want {
			t.Fatalf("%s present=%v want %v", name, got[name], want)
		}
	}
}

func TestPruneKeepsYoungPairs(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 10; i++ {
		name := fmt.Sprintf("p-%d", i)
		pair(t, dir, name, verify([]byte(name)), time.Duration(i)*time.Minute)
	}
	removed, err := Prune(dir, "p-", 0, 15*time.Minute, now, verify)
	if err != nil || removed != 0 || len(names(t, dir)) != 20 {
		t.Fatalf("removed %d, %v, %d entries", removed, err, len(names(t, dir)))
	}
}

func TestPruneKeepsMismatchedReceipt(t *testing.T) {
	dir := t.TempDir()
	pair(t, dir, "p-bad", "wrong", 5*time.Hour)
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("p-ok%d", i)
		pair(t, dir, name, verify([]byte(name)), time.Hour+time.Duration(i)*time.Minute)
	}
	removed, err := Prune(dir, "p-", 2, 15*time.Minute, now, verify)
	if err != nil || removed != 1 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	got := names(t, dir)
	// The bad pair does not count toward keep: two good pairs stay besides it.
	for _, n := range []string{"p-bad", "p-bad.revision", "p-ok0", "p-ok1"} {
		if !got[n] {
			t.Fatalf("%s removed", n)
		}
	}
	if got["p-ok2"] || got["p-ok2.revision"] {
		t.Fatal("oldest verified pair stayed")
	}
}

func TestPruneKeepsMissingReceiptAndOtherPrefix(t *testing.T) {
	dir := t.TempDir()
	pair(t, dir, "p-norecp", "", 5*time.Hour)
	pair(t, dir, "q-other", verify([]byte("q-other")), 5*time.Hour)
	removed, err := Prune(dir, "p-", 0, 15*time.Minute, now, verify)
	if err != nil || removed != 0 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if got := names(t, dir); len(got) != 3 {
		t.Fatalf("entries %v", got)
	}
}

func TestPruneRemovesOldOrphanReceiptOnly(t *testing.T) {
	dir := t.TempDir()
	pair(t, dir, "p-gone", "x", time.Hour)
	pair(t, dir, "p-new", "x", time.Minute)
	for n, age := range map[string]time.Duration{"p-gone": time.Hour, "p-new": time.Minute} {
		at := now.Add(-age)
		if err := os.Chtimes(filepath.Join(dir, n+".revision"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"p-gone", "p-new"} {
		if err := os.Remove(filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Prune(dir, "p-", 0, 15*time.Minute, now, verify); err != nil {
		t.Fatal(err)
	}
	got := names(t, dir)
	if got["p-gone.revision"] || !got["p-new.revision"] {
		t.Fatalf("entries %v", got)
	}
}

func TestPruneBoundsWorkPerCall(t *testing.T) {
	dir := t.TempDir()
	total := 32 + MaxRemovalsPerCall + 40
	for i := 0; i < total; i++ {
		name := fmt.Sprintf("p-%04d", i)
		pair(t, dir, name, verify([]byte(name)), time.Hour+time.Duration(i)*time.Minute)
	}
	removed, err := Prune(dir, "p-", 32, 15*time.Minute, now, verify)
	if err != nil || removed != MaxRemovalsPerCall {
		t.Fatalf("first call removed %d, %v; want %d", removed, err, MaxRemovalsPerCall)
	}
	removed, err = Prune(dir, "p-", 32, 15*time.Minute, now, verify)
	if err != nil || removed != 40 {
		t.Fatalf("second call removed %d, %v; want 40", removed, err)
	}
	// The newest 32 (indices 0..31) remain with their receipts.
	got := names(t, dir)
	if len(got) != 64 {
		t.Fatalf("%d entries remain, want 64", len(got))
	}
	for i := 0; i < 32; i++ {
		name := fmt.Sprintf("p-%04d", i)
		if !got[name] || !got[name+".revision"] {
			t.Fatalf("newest pair %s was removed", name)
		}
	}
}

func TestPruneAgesByReceiptNotContent(t *testing.T) {
	dir := t.TempDir()
	// The content is an hour old but was displaced a minute ago.
	pair(t, dir, "rec-old-content", "rev:rec-old-content", time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "rec-old-content.revision"), now.Add(-time.Minute), now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	removed, err := Prune(dir, "rec-", 0, 15*time.Minute, now, verify)
	if err != nil || removed != 0 || !names(t, dir)["rec-old-content"] {
		t.Fatalf("removed=%d err=%v names=%v", removed, err, names(t, dir))
	}
}
