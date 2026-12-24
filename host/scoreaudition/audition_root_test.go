package scoreaudition

import (
	"path/filepath"
	"testing"
)

// A pack score analyzed from an unrelated working directory resolves its
// pack from the score's folder when ScorePath names the score, with no
// explicit asset root: the isolated project, not the CWD, decides.
func TestAnalyzeResolvesPackFromScorePath(t *testing.T) {
	score, dir, _ := packScore(t, 4000)
	t.Chdir(t.TempDir())
	if _, err := Analyze(score, Options{ScorePath: filepath.Join(dir, "song.cicada"), TempDir: t.TempDir()}); err != nil {
		t.Fatalf("Analyze via ScorePath: %v", err)
	}
}

// AssetRoot alone (and PackRoot distinct from it) each resolve the pack.
func TestAnalyzeResolvesPackFromAssetAndPackRoots(t *testing.T) {
	score, dir, _ := packScore(t, 4000)
	if _, err := Analyze(score, Options{AssetRoot: dir, TempDir: t.TempDir()}); err != nil {
		t.Fatalf("Analyze via AssetRoot: %v", err)
	}
	// A pack-only score under an empty asset root still renders when the
	// pack root names the project: the stem render gets both roots.
	if _, err := Analyze(score, Options{AssetRoot: t.TempDir(), PackRoot: dir, TempDir: t.TempDir()}); err != nil {
		t.Fatalf("Analyze via PackRoot: %v", err)
	}
	// Roots precedence: AssetRoot wins over AssetDir and ScorePath.
	assetRoot, packRoot := Roots(Options{AssetRoot: dir, AssetDir: t.TempDir(), ScorePath: filepath.Join(t.TempDir(), "song.cicada")})
	if assetRoot != dir || packRoot != dir {
		t.Fatalf("Roots = %q, %q; want both to be %q", assetRoot, packRoot, dir)
	}
	assetRoot, packRoot = Roots(Options{ScorePath: filepath.Join(dir, "song.cicada")})
	if assetRoot != dir || packRoot != dir {
		t.Fatalf("Roots from ScorePath = %q, %q; want %q, %q", assetRoot, packRoot, dir, dir)
	}
}
