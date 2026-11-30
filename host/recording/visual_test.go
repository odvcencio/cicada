package recording

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/internal/testwav"
)

func TestVisualSamplerMapsKeepStereoAndEarlierPins(t *testing.T) {
	dir := t.TempDir()
	soft, err := ImportVisualSample(dir, "Soft C4.wav", testwav.Bytes(48000, 2, 16, 4096, 1))
	if err != nil {
		t.Fatal(err)
	}
	loud, err := ImportVisualSample(dir, "Loud C4.wav", testwav.Bytes(48000, 1, 16, 4096, 1))
	if err != nil {
		t.Fatal(err)
	}
	m := NewVisualMap("my_bell")
	m.Assets = []Asset{soft, loud}
	m.Zones = []Zone{
		{Asset: soft.ID, Root: 60, KeyLow: 48, KeyHigh: 72, VelocityLow: 1, VelocityHigh: 63, Layer: 32, Count: 1, Gain: 1},
		{Asset: loud.ID, Root: 60, KeyLow: 48, KeyHigh: 72, VelocityLow: 64, VelocityHigh: 127, Layer: 95, Group: 1, Count: 1, Gain: 1},
	}
	code := func() []byte {
		t.Helper()
		out, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return append(out, '\n')
	}
	previous := code()
	name, path, pin, err := SaveVisualMap(dir, previous)
	if err != nil || name != m.ID || !IsVisualMap(path, pin) {
		t.Fatal(name, path, pin, err)
	}
	bank, err := instrumentpack.Load(dir, path, pin)
	if err != nil {
		t.Fatal(err)
	}
	if len(bank.Zones[0].Region.Right) != soft.Frames || !bank.HasAttackZone(60, 16) || !bank.HasAttackZone(60, 108) {
		t.Fatal("the saved map lost its stereo audio or a mapped dynamic")
	}
	m.Zones[1].VelocityLow = 63
	if _, _, _, err := SaveVisualMap(dir, code()); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("overlapping layers did not fail with their cause: %v", err)
	}
	m.Zones[1].VelocityLow, m.Zones[1].KeyHigh = 64, 67
	_, updated, nextPin, err := SaveVisualMap(dir, code())
	if err != nil || updated == path || nextPin == pin {
		t.Fatal(updated, nextPin, err)
	}
	if original, err := ReadVisualMap(dir, path, pin); err != nil || !bytes.Equal(original, previous) {
		t.Fatal("the previous map must remain intact for Undo", err)
	}
	if current, err := ReadVisualMap(dir, updated, nextPin); err != nil || !bytes.Equal(current, code()) {
		t.Fatal("saving a visual map changed the supplied code", err)
	}
}
