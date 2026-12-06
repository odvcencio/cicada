package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/notation"
)

const clipSettingsFrames = 4800

// clipSettingsAsset writes a stereo 16-bit ramp (or its mirror) and returns
// its asset declaration.
func clipSettingsAsset(t *testing.T, root, name string, backwards bool) string {
	t.Helper()
	data := testwav.Bytes(48000, 2, 16, clipSettingsFrames, 1)
	for i := 0; i < clipSettingsFrames; i++ {
		at := i
		if backwards {
			at = clipSettingsFrames - 1 - i
		}
		sample := uint16(int16(at*5 - 12000))
		binary.LittleEndian.PutUint16(data[44+i*4:], sample)
		binary.LittleEndian.PutUint16(data[44+i*4+2:], sample)
	}
	if err := os.WriteFile(filepath.Join(root, name+".wav"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`asset %s "%s.wav" { sha256 = "%x" format = wav frames = %d rate = 48000Hz channels = 2 }`, name, name, sha256.Sum256(data), clipSettingsFrames)
}

// renderClipScore renders the declarations as an arrangement of one audio
// placement at the second beat and returns the WAV bytes.
func renderClipScore(t *testing.T, root, declarations, placement string) []byte {
	t.Helper()
	source := fmt.Sprintf(`cicada 2
tempo 120
%s
track vox audio {}
arrange {
 place one vox %s
 marker end { at = 1440ticks }
}
`, declarations, placement)
	score, ds := notation.Parse([]byte(source))
	if score == nil {
		t.Fatal(ds)
	}
	var wav bytes.Buffer
	if _, err := WAV(score, Options{AssetRoot: root, Bits: 32, Block: 128, TailSec: .02}, &wav); err != nil {
		t.Fatalf("%v\n%s", err, source)
	}
	return wav.Bytes()
}

func TestClipSettingsPlacementGainEqualsClipGain(t *testing.T) {
	root := t.TempDir()
	forward := clipSettingsAsset(t, root, "ramp", false)
	placed := renderClipScore(t, root, forward+"\nclip c ramp { start = 0frames end = 4800frames gain = 3dB fade_in = 100frames fade_out = 60frames }", "c { at = 240ticks length = 960ticks gain = -6dB }")
	declared := renderClipScore(t, root, forward+"\nclip c ramp { start = 0frames end = 4800frames gain = -3dB fade_in = 100frames fade_out = 60frames }", "c { at = 240ticks length = 960ticks }")
	if !bytes.Equal(placed, declared) {
		t.Fatal("a placement gain of -6dB does not render as a clip gain 6dB lower")
	}
	louder := renderClipScore(t, root, forward+"\nclip c ramp { start = 0frames end = 4800frames gain = 3dB fade_in = 100frames fade_out = 60frames }", "c { at = 240ticks length = 960ticks }")
	if bytes.Equal(placed, louder) {
		t.Fatal("the placement gain changed nothing")
	}
}

func TestClipSettingsPlacementOffsetEqualsLaterStart(t *testing.T) {
	root := t.TempDir()
	forward := clipSettingsAsset(t, root, "ramp", false)
	placed := renderClipScore(t, root, forward+"\nclip c ramp { start = 0frames end = 4800frames fade_in = 100frames fade_out = 60frames }", "c { at = 240ticks length = 960ticks offset = 1000frames }")
	declared := renderClipScore(t, root, forward+"\nclip c ramp { start = 1000frames end = 4800frames fade_in = 0frames fade_out = 60frames }", "c { at = 240ticks length = 960ticks }")
	if !bytes.Equal(placed, declared) {
		t.Fatal("a placement offset of 1000 frames does not render as a clip that starts 1000 frames later with no fade-in")
	}
	// 20ms is exactly 960 frames at 48 kHz, and a gain of 0dB adds no entry.
	clip := forward + "\nclip c ramp { start = 0frames end = 4800frames fade_in = 100frames fade_out = 60frames }"
	inMS := renderClipScore(t, root, clip, "c { at = 240ticks length = 960ticks offset = 20ms gain = 0dB }")
	inFrames := renderClipScore(t, root, clip, "c { at = 240ticks length = 960ticks offset = 960frames }")
	if !bytes.Equal(inMS, inFrames) {
		t.Fatal("an offset of 20ms does not render as 960 frames")
	}
}

func TestClipSettingsReverseRendersTheRegionBackwards(t *testing.T) {
	root := t.TempDir()
	forward := clipSettingsAsset(t, root, "ramp", false)
	mirror := clipSettingsAsset(t, root, "mirror", true)
	decl := forward + "\n" + mirror + "\n"
	place := "c { at = 240ticks length = 960ticks%s }"
	cases := []struct {
		name, reversed, mirrored, extra string
	}{
		{"whole region", "clip c ramp { start = 0frames end = 4800frames fade_in = 100frames fade_out = 60frames reverse = on }", "clip c mirror { start = 0frames end = 4800frames fade_in = 100frames fade_out = 60frames }", ""},
		// Frames 500..4000 reversed are mirror frames 800..4300.
		{"inner region", "clip c ramp { start = 500frames end = 4000frames reverse = on }", "clip c mirror { start = 800frames end = 4300frames }", ""},
		// Reverse comes before the offset: skip 1000 frames of the reversed audio.
		{"offset after reverse", "clip c ramp { start = 0frames end = 4800frames fade_in = 100frames reverse = on }", "clip c mirror { start = 1000frames end = 4800frames }", " offset = 1000frames"},
		{"gain", "clip c ramp { start = 0frames end = 4800frames reverse = on }", "clip c mirror { start = 0frames end = 4800frames gain = -4.5dB }", " gain = -4.5dB"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := renderClipScore(t, root, decl+c.reversed, fmt.Sprintf(place, c.extra))
			want := renderClipScore(t, root, decl+c.mirrored, fmt.Sprintf(place, ""))
			if !bytes.Equal(got, want) {
				t.Fatal("a reversed clip does not render as the mirrored asset played forwards")
			}
		})
	}
	forwardPlay := renderClipScore(t, root, decl+"clip c ramp { start = 0frames end = 4800frames }", fmt.Sprintf(place, ""))
	reversedPlay := renderClipScore(t, root, decl+"clip c ramp { start = 0frames end = 4800frames reverse = on }", fmt.Sprintf(place, ""))
	if bytes.Equal(forwardPlay, reversedPlay) {
		t.Fatal("reverse = on changed nothing")
	}
}

func TestClipSettingsOnePlacementSharedAndTwoLevels(t *testing.T) {
	root := t.TempDir()
	forward := clipSettingsAsset(t, root, "ramp", false)
	source := fmt.Sprintf(`cicada 2
tempo 120
%s
clip c ramp { start = 0frames end = 4800frames }
track vox audio {}
arrange {
 place a vox c { at = 0ticks length = 480ticks gain = -6dB }
 place b vox c { at = 480ticks length = 480ticks gain = -12dB }
 place d vox c { at = 960ticks length = 480ticks gain = -6dB }
 marker end { at = 1440ticks }
}
`, forward)
	score, ds := notation.Parse([]byte(source))
	if score == nil {
		t.Fatal(ds)
	}
	var wav bytes.Buffer
	if _, err := WAV(score, Options{AssetRoot: root, Bits: 32, Block: 128, TailSec: .02}, &wav); err != nil {
		t.Fatal(err)
	}
}
