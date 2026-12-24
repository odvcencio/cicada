package keyboard

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"

	"m31labs.dev/cicada/instrument/keyboardpresets"
)

func TestAllPatchesPrepareAndRenderWithoutAllocating(t *testing.T) {
	for _, name := range Names {
		t.Run(name, func(t *testing.T) {
			s, err := DefaultSpec(name)
			if err != nil || Name(s.Patch) != name {
				t.Fatalf("patch lookup: %v", err)
			}
			for _, rate := range []int{44100, 48000, 96000, 192000} {
				v, err := New(rate, &s)
				if err != nil {
					t.Fatalf("prepare at %d: %v", rate, err)
				}
				var energy float64
				var noteErr error
				allocs := testing.AllocsPerRun(5, func() {
					v.Reset()
					for _, note := range [4]uint8{48, 60, 64, 67} {
						noteErr = v.NoteOn(note, 102)
					}
					for frame := 0; frame < 4096; frame++ {
						if frame == 2048 {
							v.AllNotesOff()
						}
						l, r := v.NextStereo()
						energy += float64(l)*float64(l) + float64(r)*float64(r)
					}
				})
				if noteErr != nil || allocs != 0 || energy <= 0 || math.IsNaN(energy) || math.IsInf(energy, 0) {
					t.Fatalf("rate=%d err=%v allocations=%g energy=%g", rate, noteErr, allocs, energy)
				}
			}
		})
	}
}

func TestCalibratedPatchesRenderWithoutAllocating(t *testing.T) {
	for _, name := range Names {
		t.Run(name, func(t *testing.T) {
			s, err := DefaultSpec(name)
			if err != nil {
				t.Fatalf("patch lookup: %v", err)
			}
			raw, err := New(48000, &s)
			if err != nil {
				t.Fatalf("prepare raw: %v", err)
			}
			v, err := NewCalibrated(48000, &s)
			if err != nil {
				t.Fatalf("prepare calibrated: %v", err)
			}
			gain := LevelTrimLinear(s.Patch)
			play := func(voice interface {
				Reset()
				NoteOn(uint8, uint8) error
				AllNotesOff()
				NextStereo() (float32, float32)
			}, out []float32) error {
				voice.Reset()
				for _, note := range [4]uint8{48, 60, 64, 67} {
					if err := voice.NoteOn(note, 102); err != nil {
						return err
					}
				}
				for frame := 0; frame < len(out)/2; frame++ {
					if frame == len(out)/4 {
						voice.AllNotesOff()
					}
					out[2*frame], out[2*frame+1] = voice.NextStereo()
				}
				return nil
			}
			want := make([]float32, 8192)
			got := make([]float32, 8192)
			if err := play(raw, want); err != nil {
				t.Fatalf("raw note: %v", err)
			}
			var noteErr error
			allocs := testing.AllocsPerRun(5, func() { noteErr = play(v, got) })
			if noteErr != nil || allocs != 0 {
				t.Fatalf("err=%v allocations=%g", noteErr, allocs)
			}
			for i := range want {
				if got[i] != want[i]*gain {
					t.Fatalf("sample %d = %g, want raw %g x trim %g", i, got[i], want[i], gain)
				}
			}
		})
	}
}

func TestCompoundValidationAndFloat32Boundaries(t *testing.T) {
	for _, name := range []string{"tine_ep", "clav", "soft_pad", "string_machine", "fm_ep"} {
		s, _ := DefaultSpec(name)
		for _, p := range Parameters(name) {
			if p.Name == "release" || p.Name == "pickup_distance" || p.Name == "tangent" || p.Name == "gain" {
				s.Controls[p.Index] = p.Min
			}
		}
		if _, err := New(48000, &s); err != nil {
			t.Fatalf("valid float32 boundary %s: %v", name, err)
		}
	}
	for _, name := range []string{"poly_keys", "string_machine", "fm_ep"} {
		s, _ := DefaultSpec(name)
		switch name {
		case "poly_keys":
			s.Controls[1], s.Controls[2] = 0, 0
		case "string_machine":
			s.Controls[1], s.Controls[2], s.Controls[3] = 0, 0, 0
		default:
			for op := 0; op < 6; op++ {
				s.Controls[14+op*12] = 0
			}
		}
		if err := Validate(&s); err == nil {
			t.Fatalf("accepted silent compound patch %s", name)
		}
	}
	s, _ := DefaultSpec("tine_ep")
	s.Controls[127] = 1
	if _, err := New(48000, &s); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []float32{0, 8.5, float32(math.NaN())} {
		s.Controls[127] = bad
		if _, err := New(48000, &s); err == nil {
			t.Fatalf("accepted voice limit %g", bad)
		}
	}
}

func TestDefaultSpecDelegatesUnchanged(t *testing.T) {
	for _, name := range Names {
		got, err := DefaultSpec(name)
		want, wantErr := keyboardpresets.DefaultSpec(name)
		if err != nil || wantErr != nil || got != want {
			t.Fatalf("%s: delegate differs (%v, %v)", name, err, wantErr)
		}
	}
	hash := sha256.New()
	for _, name := range Names {
		spec, err := DefaultSpec(name)
		if err != nil {
			t.Fatal(err)
		}
		_ = binary.Write(hash, binary.LittleEndian, spec.Patch)
		_ = binary.Write(hash, binary.LittleEndian, spec.Controls[:])
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != "f00b7923e2695cb8e55930ce22dec2e9f8b095c7f61a19f45887cb81e79a8605" {
		t.Fatalf("preset table changed: %s", got)
	}
}

func TestEPVelocityResponseCatalogAndValidation(t *testing.T) {
	for _, name := range []string{"tine_ep", "tine_bell", "tine_bark", "tine_tremolo", "reed_ep", "reed_tremolo"} {
		var parameter *Parameter
		for _, p := range Parameters(name) {
			if p.Name == "velocity_response" {
				parameter = &p
				break
			}
		}
		if parameter == nil || parameter.Index != 12 || parameter.Min != 0 || parameter.Max != 1 || !parameter.Integer {
			t.Fatalf("%s velocity_response catalog entry = %+v", name, parameter)
		}
		s, err := DefaultSpec(name)
		if err != nil || s.Controls[12] != 0 {
			t.Fatalf("%s changed default response: value=%g err=%v", name, s.Controls[12], err)
		}
		for _, response := range []float32{0, 1} {
			s.Controls[12] = response
			if _, err := New(48000, &s); err != nil {
				t.Errorf("%s velocity_response %g rejected: %v", name, response, err)
			}
		}
	}
	for _, bad := range []float32{-1, .5, 2} {
		s, _ := DefaultSpec("tine_ep")
		s.Controls[12] = bad
		if _, err := New(48000, &s); err == nil {
			t.Errorf("accepted velocity_response %g", bad)
		}
	}
	if hasParameter(Parameters("clav"), "velocity_response") {
		t.Fatal("velocity_response unexpectedly added to clav")
	}
}

func hasParameter(parameters []Parameter, name string) bool {
	for _, p := range parameters {
		if p.Name == name {
			return true
		}
	}
	return false
}

func TestEPVelocityResponseAudibleAndDeterministic(t *testing.T) {
	s, err := DefaultSpec("tine_ep")
	if err != nil {
		t.Fatal(err)
	}
	render := func(response float32) []float32 {
		t.Helper()
		spec := s
		spec.Controls[12] = response
		voice, err := New(48000, &spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := voice.NoteOn(60, 127); err != nil {
			t.Fatal(err)
		}
		out := make([]float32, 2048)
		for n := 0; n < len(out)/2; n++ {
			out[2*n], out[2*n+1] = voice.NextStereo()
		}
		return out
	}
	legacy, measured := render(0), render(1)
	repeat := render(1)
	different := false
	for n := range measured {
		if measured[n] != repeat[n] {
			t.Fatalf("measured response is nondeterministic at sample %d", n)
		}
		if measured[n] != legacy[n] {
			different = true
		}
	}
	if !different {
		t.Fatal("measured velocity response did not change rendered audio")
	}
}
