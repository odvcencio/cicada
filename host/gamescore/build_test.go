package gamescore

import (
	"encoding/binary"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/sdk/gosxhost"
)

func loadExample(t *testing.T, name string) *project.Project {
	t.Helper()
	score, ds, err := project.LoadScore(filepath.Join("..", "..", "examples", name), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	p, ds := project.FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	return p
}

func TestBuildExampleScores(t *testing.T) {
	for _, name := range []string{"game-director.cicada", "game-music.cicada"} {
		for _, rate := range []int{44100, 48000, 96000} {
			p := loadExample(t, name)
			pack, err := Build(p, filepath.Join("..", "..", "examples"), rate)
			if err != nil {
				t.Fatalf("%s at %d Hz: %v", name, rate, err)
			}
			data, err := pack.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			got, err := gosxhost.ParsePack(data)
			if err != nil {
				t.Fatalf("%s at %d Hz: %v", name, rate, err)
			}
			if got.SampleRate != rate || got.Surface.SampleRate != rate {
				t.Fatalf("%s: rate %d/%d, want %d", name, got.SampleRate, got.Surface.SampleRate, rate)
			}
			if got.Kernel != gosxhost.KernelCore {
				t.Fatalf("%s needs kernel flavor %d, want the core kernel", name, got.Kernel)
			}
			if got.TempoMilli == 0 || len(got.Surface.States) != 2 {
				t.Fatalf("%s: tempo %d states %d", name, got.TempoMilli, len(got.Surface.States))
			}
		}
	}
}

func TestBuildRefusesScoreWithoutLiveBlock(t *testing.T) {
	score, ds, err := project.LoadScore(filepath.Join("..", "..", "examples", "first-acid.cicada"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = ds
	p, _ := project.FromScore(score)
	if _, err := Build(p, filepath.Join("..", "..", "examples"), 48000); err == nil {
		t.Fatal("Build accepted a score without a live block")
	}
}

func TestImageCapabilitiesAddsVersionBits(t *testing.T) {
	image := make([]byte, 32)
	copy(image, "CIC1")
	image[4] = 15 // version 15 needs unified-image support (bit 16)
	if got := ImageCapabilities(image); got != 1<<16 {
		t.Fatalf("v15 capabilities = %#x", got)
	}
	image[4] = 18
	if got := ImageCapabilities(image); got != 1<<16|1<<18|1<<19|1<<21 {
		t.Fatalf("v18 capabilities = %#x", got)
	}
	image[4], image[30] = 13, 0x01
	if got := ImageCapabilities(image); got != 1 {
		t.Fatalf("v13 capabilities = %#x", got)
	}
}

func TestImageCapabilitiesAddsMetersBitOnlyWithMeterFlag(t *testing.T) {
	image := make([]byte, 32)
	copy(image, "CIC1")
	binary.LittleEndian.PutUint16(image[4:6], 18)
	plain := ImageCapabilities(image)
	if plain&gosxhost.CapabilityMeters != 0 {
		t.Fatalf("plain 4/4 capabilities = %#x, must not gain CapabilityMeters (pack bytes must stay unchanged)", plain)
	}
	if err := gosxhost.DefaultBackend().CheckRequiredCapabilities(plain); err != nil {
		t.Fatalf("legacy backend refused a plain mask: %v", err)
	}
	binary.LittleEndian.PutUint32(image[8:12], kernelimage.MeterFlag)
	metered := ImageCapabilities(image)
	if metered&gosxhost.CapabilityMeters == 0 {
		t.Fatalf("metered capabilities = %#x, want CapabilityMeters", metered)
	}
	if err := gosxhost.DefaultBackend().CheckRequiredCapabilities(metered); err == nil {
		t.Fatal("legacy backend accepted a metered mask")
	}
	if got := ImageCapabilities(image[:16]); got != 0 {
		t.Fatalf("short header capabilities = %#x, want 0 without panicking", got)
	}
	bad := append([]byte(nil), image...)
	copy(bad, "BAD1")
	if got := ImageCapabilities(bad); got != 0 {
		t.Fatalf("bad-magic capabilities = %#x, want 0", got)
	}
}

func TestBuildMeteredScoreRequiresMetersCapability(t *testing.T) {
	p := loadExample(t, "game-music.cicada")
	p.Format, p.Version = project.FormatID3, 3 // a meter requires cicada.project/3
	p.Meter = &project.Meter{Numerator: 3, Denominator: 4}
	_, err := Build(p, filepath.Join("..", "..", "examples"), 48000)
	if err == nil || !strings.Contains(err.Error(), "meters (bit 23)") {
		t.Fatalf("Build metered score err = %v, want a named meters refusal (the GoSX host cannot play a meter other than 4/4)", err)
	}
}

func TestGoSXMaskCoversKernelAdvertisedCapabilities(t *testing.T) {
	backend := gosxhost.DefaultBackend()
	advertised := kernelimage.KernelAdvertisedCapabilities | uint32(kernelimage.KeysCapability)
	if missing := advertised &^ backend.SupportedCapabilities; missing != 0 {
		t.Fatalf("GoSX SupportedCapabilities %#x does not cover kernel advertised %#x (missing %#x); the stock kernel cannot negotiate", backend.SupportedCapabilities, advertised, missing)
	}
}
