package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/testband"
)

func TestCheckWAM2Limits(t *testing.T) {
	source, root := testband.Source(t)
	path := filepath.Join(root, "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &stdout, &stderr); err != nil {
		t.Fatalf("browser profile rejected the band fixture: %v\n%s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "band kernel: needs cicada-band.wasm") {
		t.Fatalf("browser profile did not accept the band kernel fixture:\n%s", stdout.String())
	}

	// WAM2 currently builds only portable images, not the band image accepted
	// by the browser profile. Keep the check refusal aligned with real export.
	exportErr := exportWAM2(t, path)
	if exportErr == nil {
		t.Fatal("WAM2 exported a score that needs a band image")
	}
	stdout.Reset()
	stderr.Reset()
	if err := checkCommand([]string{"--profile", "wam2", path}, &stdout, &stderr); err == nil {
		t.Fatalf("WAM2 profile accepted a band image refusal:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "WAM2 profile at 44100 Hz: "+exportErr.Error()) {
		t.Fatalf("WAM2 check refusal does not match export error %q:\n%s", exportErr, stderr.String())
	}
}
