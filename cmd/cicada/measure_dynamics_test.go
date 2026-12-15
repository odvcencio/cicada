package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

func dynamicsCheck(t *testing.T, doc measureDocument, name string) measureCheck {
	t.Helper()
	if len(doc.Files) != 1 {
		t.Fatalf("files = %d, want 1", len(doc.Files))
	}
	for _, c := range doc.Files[0].Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q missing from %+v", name, doc.Files[0].Checks)
	return measureCheck{}
}

func TestMeasureBurstAndMonoLossPassAndSilent(t *testing.T) {
	path := measureTestWAV(t, "tone.wav", 48000, 2, 2, 0.25, 0)
	for _, args := range [][]string{
		{path, "--json", "--burst-max", "6", "--mono-loss-max", "6"},
		{path, "--json", "--burst-max=6", "--mono-loss-max=6"},
	} {
		code, doc, _ := runMeasure(t, args...)
		if code != 0 || !doc.OK {
			t.Fatalf("args %v: code %d, doc %+v", args, code, doc)
		}
		if got := len(doc.Files[0].Checks); got != 2 {
			t.Fatalf("args %v: checks = %d, want 2", args, got)
		}
		for _, name := range []string{"max_burst_db", "max_mono_loss_db"} {
			if c := dynamicsCheck(t, doc, name); !c.Pass || c.Value == nil || c.Limit != 6 {
				t.Errorf("args %v: check %+v should pass at limit 6", args, c)
			}
		}
	}
	silent := measureTestWAV(t, "silent.wav", 48000, 2, 2, 0, 0)
	code, doc, _ := runMeasure(t, silent, "--json", "--burst-max=6", "--mono-loss-max=6")
	if code != 1 || doc.OK {
		t.Fatalf("code %d, doc %+v, want exit 1", code, doc)
	}
	for _, name := range []string{"max_burst_db", "max_mono_loss_db"} {
		if c := dynamicsCheck(t, doc, name); c.Pass || c.Value != nil {
			t.Errorf("silent check %+v should fail with nil value", c)
		}
	}
}

func TestMeasureBurstAndMonoLossBadThresholds(t *testing.T) {
	path := measureTestWAV(t, "tone.wav", 48000, 2, 2, 0.25, 0)
	for _, args := range [][]string{
		{path, "--burst-max=-1"}, {path, "--burst-max", "Inf"},
		{path, "--burst-max", "NaN"}, {path, "--burst-max"},
		{path, "--mono-loss-max", "-1"}, {path, "--mono-loss-max=Inf"},
		{path, "--mono-loss-max=NaN"}, {path, "--mono-loss-max"},
	} {
		if code, _, _ := runMeasure(t, args...); code != 2 {
			t.Errorf("args %v: code %d, want usage 2", args, code)
		}
	}
}

func TestMeasureMonoLossInvertedRightChannel(t *testing.T) {
	path := measureTestWAV(t, "inverted.wav", 48000, 2, 2, 0.25, 0)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Negate every right-channel sample in the data chunk.
	for off := bytes.Index(raw, []byte("data")) + 8 + 2; off+2 <= len(raw); off += 4 {
		v := int16(binary.LittleEndian.Uint16(raw[off : off+2]))
		binary.LittleEndian.PutUint16(raw[off:off+2], uint16(-v))
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	code, doc, _ := runMeasure(t, path, "--json", "--mono-loss-max", "6")
	if code != 1 || doc.OK {
		t.Fatalf("code %d, doc %+v, want exit 1", code, doc)
	}
	c := dynamicsCheck(t, doc, "max_mono_loss_db")
	if c.Pass || c.Value == nil || c.Limit != 6 {
		t.Errorf("check %+v should fail at limit 6 with a measured value", c)
	}
}

func TestMeasureBurstLimitIdentifiesOffendingFile(t *testing.T) {
	control := measureTestWAV(t, "control.wav", 48000, 1, 2, .125, 0)
	path := measureTestWAV(t, "hit.wav", 48000, 1, 2, .125, 0)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Four times the amplitude for 250 ms starting at 0.75 s.
	audio := raw[bytes.Index(raw, []byte("data"))+8:]
	for i := 36000; i < 48000; i++ {
		sample := audio[2*i:]
		binary.LittleEndian.PutUint16(sample, 4*binary.LittleEndian.Uint16(sample))
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	code, doc, _ := runMeasure(t, "--json", "--burst-max=6", control, path)
	if code != 1 || doc.OK || len(doc.Files) != 2 || len(doc.Files[0].Checks) != 1 || len(doc.Files[1].Checks) != 1 ||
		!doc.Files[0].Checks[0].Pass || doc.Files[1].Checks[0].Pass {
		t.Fatalf("exit %d, checks %+v", code, doc)
	}
	hit := doc.Files[1]
	if hit.BurstAtSeconds == nil || *hit.BurstAtSeconds != .75 || hit.MaxBurstDB == nil || *hit.MaxBurstDB < 12 || *hit.MaxBurstDB > 12.05 {
		t.Fatalf("expected 12.04 dB at 0.75 s, got %+v", hit)
	}
	var stdout, stderr bytes.Buffer
	if code := measureCommand([]string{path}, &stdout, &stderr); code != 0 || !bytes.Contains(stdout.Bytes(), []byte("12.04 dB at 0.75 s")) {
		t.Fatalf("exit %d: %s %s", code, stdout.String(), stderr.String())
	}
}
