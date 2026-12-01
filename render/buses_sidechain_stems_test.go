package render

import (
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestGroupBusesStemsAndVerifyStems(t *testing.T) {
	src := `cicada 2
tempo 120

fx room reverb { size = 0.6 mix = 0.2 }
fx warm drive { gain = 6dB }

bus drums {
  level = -2dB
  out = master
  send room = 0.2
}

bus synths {
  level = -1dB
  pan = 0.25
  out = music
  insert = warm
}

track kick acid {
  out = drums
}

track pad acid {
  out = synths
}

pattern p acid steps=4 { 1 . 5 . }
scene main { kick = p pad = p }
song { main }
`
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v", d)
		}
	}
	dir := filepath.Join(t.TempDir(), "stems")
	if _, err := Stems(score, Options{SampleRate: 48_000, Bits: 32}, dir); err != nil {
		t.Fatalf("Stems failed: %v", err)
	}
	for _, name := range []string{"bus-drums.wav", "bus-synths.wav", "music.wav", "sfx.wav", "master.wav"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("missing stem %s: %v", name, err)
		}
	}
	verified, err := VerifyStems(score, dir, VerifyStemsOptions{ResidualMaxDB: -80})
	if err != nil {
		t.Fatalf("VerifyStems failed: %v", err)
	}
	if verified.ResidualPeakDB > -80 {
		t.Fatalf("unexpected residual %g dB", verified.ResidualPeakDB)
	}
}
