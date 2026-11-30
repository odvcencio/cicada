package testpack_test

import (
	"testing"

	"m31labs.dev/cicada/internal/testpack"
)

func TestUncompressedPackHashes(t *testing.T) {
	dir := t.TempDir()
	grand := testpack.Write(t, dir, testpack.Options{ID: "grand", Uncompressed: true})
	felt := testpack.Write(t, dir, testpack.Options{ID: "felt", Frames: 2048, Uncompressed: true})
	t.Logf("grand=%s felt=%s", grand.SHA256, felt.SHA256)
	if grand.SHA256 == felt.SHA256 {
		t.Fatalf("expected distinct hashes for grand and felt, got %s", grand.SHA256)
	}
}
