package schedule_test

import (
	"testing"

	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/internal/testpack"
)

func TestCompileAndValidateSeparatePackRoot(t *testing.T) {
	assets, packs := t.TempDir(), t.TempDir()
	pack := testpack.Write(t, packs, testpack.Options{Frames: 4000})
	p := packProject(t, pack)
	opts := schedule.Options{PackRoot: packs}
	if _, err := schedule.CompileWithOptions(p, assets, 48000, 128, opts); err != nil {
		t.Fatalf("compile using fallback pack root: %v", err)
	}
	if err := schedule.Validate(p, assets, 48000, 128, opts); err != nil {
		t.Fatalf("validate using fallback pack root: %v", err)
	}
	// A manifest found in the asset root takes precedence. A pin mismatch
	// must fail rather than silently falling back to the valid pack.
	testpack.Write(t, assets, testpack.Options{Frames: 8000})
	if _, err := schedule.CompileWithOptions(p, assets, 48000, 128, opts); err == nil {
		t.Fatal("compile accepted an asset-root manifest with the wrong pin")
	}
	if err := schedule.Validate(p, assets, 48000, 128, opts); err == nil {
		t.Fatal("validate accepted an asset-root manifest with the wrong pin")
	}
}
