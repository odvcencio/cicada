package foley

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"m31labs.dev/cicada/host/recording"
)

func TestFamily(t *testing.T) {
	for _, f := range Families {
		t.Run(f.ID, func(t *testing.T) {
			d := Default(f)
			wav, err := d.WAV(1)
			if err != nil {
				t.Fatal(err)
			}
			a, err := recording.DecodeWAV(wav)
			if err != nil {
				t.Fatal(err)
			}
			if a.Rate != 48000 || len(a.PCM) != 96000 {
				t.Fatalf("unexpected %d frames at %d", len(a.PCM), a.Rate)
			}
			var peak, tail float32
			for i, x := range a.PCM {
				peak = max(peak, x, -x)
				if i > len(a.PCM)-480 {
					tail = max(tail, x, -x)
				}
			}
			t.Logf("peak %g, tail %g", peak, tail)
			if peak < 0.003 || peak >= 1 || tail > 0.001 {
				t.Fatal("bad levels")
			}
			other, err := d.WAV(2)
			if err != nil || bytes.Equal(other, wav) {
				t.Fatal("missing variation", err)
			}
		})
	}
}

func TestBank(t *testing.T) {
	d := Default(Families[0])
	m := Manifest{Version, []Design{d}, 2}
	var buf bytes.Buffer
	if err := m.Write(t.Context(), &buf); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		f, err := z.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var got Manifest
	if err = json.Unmarshal(read("manifest.json"), &got); err != nil || len(got.Designs) != 1 || got.Designs[0] != d || got.Takes != 2 || got.Schema != Version {
		t.Fatal(got, err)
	}
	src, err := d.Source(2)
	if err != nil || string(read("cleat/cleat-02.cicada")) != src {
		t.Fatal("score mismatch", err)
	}
	wav, err := d.WAV(2)
	if err != nil || !bytes.Equal(read("cleat/cleat-02.wav"), wav) {
		t.Fatal("preview mismatch", err)
	}
	d.Spread = 0
	a, err := d.WAV(1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.WAV(16)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("zero spread should freeze the take", err)
	}
}

func TestInvalidRecipe(t *testing.T) {
	d := Default(Families[0])
	for _, m := range []Manifest{{"old", []Design{d}, 1}, {Version, []Design{d, d}, 1}, {Version, []Design{d}, 17}, {Version, []Design{{Family: "../"}}, 1}} {
		if err := m.Write(t.Context(), io.Discard); err == nil {
			t.Errorf("accepted %+v", m)
		}
	}
}

func TestTerraces(t *testing.T) {
	if _, err := renderSource(Terraces); err != nil {
		t.Fatal(err)
	}
}

func TestLimits(t *testing.T) {
	for _, f := range Families {
		d := Default(f)
		d.Seed, d.Spread, d.Pitch, d.Texture, d.Length = 999999, 100, 12, 200, 150
		d.Material = "metal"
		if _, err := d.WAV(16); err != nil {
			t.Errorf("%s: %v", f.ID, err)
		}
	}
}
