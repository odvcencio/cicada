package render

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const dynamicEQManualHeading = "## Dynamic EQ: timing and the key filter"

// dynamicEQManualScore returns the score block of the manual's section.
func dynamicEQManualScore(t *testing.T) (manual, score string) {
	t.Helper()
	data, err := os.ReadFile("../docs/audio/mix-chain.md")
	if err != nil {
		t.Fatal(err)
	}
	manual = string(data)
	at := strings.Index(manual, dynamicEQManualHeading)
	if at < 0 {
		t.Fatalf("the manual has no %q section", dynamicEQManualHeading)
	}
	rest := manual[at:]
	open := strings.Index(rest, "```cicada\n")
	if open < 0 {
		t.Fatal("the section has no score block")
	}
	rest = rest[open+len("```cicada\n"):]
	return manual, rest[:strings.Index(rest, "```")]
}

// readStemFloat32 reads a mono mix of a float32 stereo WAV.
func readStemFloat32(t *testing.T, path string) (rate int, mono []float64) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pos := 12
	var channels int
	for pos+8 <= len(data) {
		id, size := string(data[pos:pos+4]), int(binary.LittleEndian.Uint32(data[pos+4:pos+8]))
		body := data[pos+8:]
		switch id {
		case "fmt ":
			if binary.LittleEndian.Uint16(body[0:2]) != 3 {
				t.Fatalf("%s is not float WAV", path)
			}
			channels = int(binary.LittleEndian.Uint16(body[2:4]))
			rate = int(binary.LittleEndian.Uint32(body[4:8]))
		case "data":
			n := size / 4 / channels
			mono = make([]float64, n)
			for i := 0; i < n; i++ {
				var sum float64
				for c := 0; c < channels; c++ {
					sum += float64(math.Float32frombits(binary.LittleEndian.Uint32(body[(i*channels+c)*4:])))
				}
				mono[i] = sum / float64(channels)
			}
			return rate, mono
		}
		pos += 8 + size + size%2
	}
	t.Fatalf("%s has no data chunk", path)
	return 0, nil
}

// lowpass300 is a fourth-order Butterworth low-pass (two sections, Q 0.5412 and
// 1.3066), run forward once. It is a measuring tool of the test only.
func lowpass300(x []float64, rate int) []float64 {
	y := append([]float64(nil), x...)
	for _, q := range []float64{0.5411961, 1.3065630} {
		w := 2 * math.Pi * 300 / float64(rate)
		alpha := math.Sin(w) / (2 * q)
		cosw := math.Cos(w)
		a0 := 1 + alpha
		b0, b1, b2 := (1-cosw)/2/a0, (1-cosw)/a0, (1-cosw)/2/a0
		a1, a2 := -2*cosw/a0, (1-alpha)/a0
		var z1, z2 float64
		for i, v := range y {
			out := b0*v + z1
			z1 = b1*v - a1*out + z2
			z2 = b2*v - a2*out
			y[i] = out
		}
	}
	return y
}

func rmsWindow(x []float64, from, to int) float64 {
	var sum float64
	for _, v := range x[from:to] {
		sum += v * v
	}
	return math.Sqrt(sum/float64(to-from) + 1e-30)
}

// bassBand renders the stem of the bass track of a score and returns its band
// under 300 Hz.
func bassBand(t *testing.T, source string) (int, []float64) {
	t.Helper()
	score := parseCacheScore(t, source, 2)
	dir := filepath.Join(t.TempDir(), "stems")
	if _, err := Stems(score, Options{SampleRate: 48000, Bits: 32, TailSec: 3, StemTracks: []string{"bass"}}, dir); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*bass.wav"))
	if len(matches) != 1 {
		t.Fatalf("stems: %v", matches)
	}
	rate, mono := readStemFloat32(t, matches[0])
	return rate, lowpass300(mono, rate)
}

// dynamicEQRows measures the band of the bass under 300 Hz, with the insert and
// without it, in three windows after each of kicks 2 to 7 (the first and last
// of the eight are left out), and returns the mean ratio in dB.
func dynamicEQRows(t *testing.T, with, without string) [3]float64 {
	t.Helper()
	rate, a := bassBand(t, with)
	_, b := bassBand(t, without)
	beat := 60.0 / 124
	var out [3]float64
	for w, span := range [][2]float64{{.03, .08}, {.15, .20}, {.275, .325}} {
		var sum float64
		for k := 1; k <= 6; k++ {
			from, to := int((float64(k)*beat+span[0])*float64(rate)), int((float64(k)*beat+span[1])*float64(rate))
			sum += 20 * math.Log10(rmsWindow(a, from, to)/rmsWindow(b, from, to))
		}
		out[w] = sum / 6
	}
	return out
}

func dynamicEQRowText(label string, v [3]float64) string {
	cells := make([]string, 3)
	for i, x := range v {
		s := fmt.Sprintf("%.1f dB", x)
		if s == "-0.0 dB" {
			s = "0.0 dB"
		}
		cells[i] = s
	}
	return "| " + label + " | " + strings.Join(cells, " | ") + " |"
}

// The manual's tables are measured on the manual's own score: this test takes
// the score block from docs/audio/mix-chain.md, renders the bass stem with and
// without the insert, and requires every row of the section's tables to be
// the measured one. A row that drifts, or a score block that changes, fails.
func TestDynamicEQManualTablesAreMeasured(t *testing.T) {
	manual, block := dynamicEQManualScore(t)
	if !strings.Contains(block, "key_highpass = 100Hz") || !strings.Contains(block, "sidechain = kick") {
		t.Fatalf("the manual's block is not the key high-pass score:\n%s", block)
	}
	strip := func(s string) string {
		s = strings.Replace(s, " key_highpass = 100Hz", "", 1)
		return s
	}
	without := strings.Replace(strings.Replace(block, "track bass acid { insert = lowduck }", "track bass acid {}", 1), "fx lowduck", "// fx lowduck", 1)
	if without == block {
		t.Fatal("could not remove the insert from the block")
	}
	shortKick := func(s string) string {
		return strings.Replace(s, "track kick drums {}", "track kick drums { bd_decay = 120ms }", 1)
	}
	type row struct {
		label      string
		with, none string
	}
	rows := []row{
		{"none (default)", strip(block), without},
		{"`key_highpass = 100Hz`", block, without},
		{"`key_highpass = 150Hz`", strings.Replace(block, "key_highpass = 100Hz", "key_highpass = 150Hz", 1), without},
		{"`key_highpass = 200Hz`", strings.Replace(block, "key_highpass = 100Hz", "key_highpass = 200Hz", 1), without},
		{"`key_highpass = 300Hz`", strings.Replace(block, "key_highpass = 100Hz", "key_highpass = 300Hz", 1), without},
		{"`dyn_release = 10ms`", strings.Replace(strip(block), "sidechain = kick", "sidechain = kick dyn_release = 10ms", 1), without},
	}
	short := []row{
		{"`dyn_release = 20ms`", shortKick(strings.Replace(strip(block), "sidechain = kick", "sidechain = kick dyn_release = 20ms", 1)), shortKick(without)},
		{"80 ms (default)", shortKick(strip(block)), shortKick(without)},
		{"`dyn_release = 300ms`", shortKick(strings.Replace(strip(block), "sidechain = kick", "sidechain = kick dyn_release = 300ms", 1)), shortKick(without)},
	}
	for _, r := range append(rows, short...) {
		line := dynamicEQRowText(r.label, dynamicEQRows(t, r.with, r.none))
		t.Log(line)
		if !strings.Contains(manual, line) {
			t.Errorf("the manual has no row\n%s", line)
		}
	}
}

// The fixture of the low-band-duck card (the default kick): without a key
// filter the band under 300 Hz is still about 7 dB down at 300 ms after the
// kick; key_highpass = 100Hz brings it within 1 dB of unity there and still
// ducks the band by more than 6 dB at the hit. A shorter dyn_release alone does
// not: with the default kick the tail of the kick is the key, and 10 ms leaves
// the band more than 5 dB down. With a short kick the release is what decides.
func TestDynamicEQKeyHighpassOnTheCardFixture(t *testing.T) {
	_, block := dynamicEQManualScore(t)
	without := strings.Replace(strings.Replace(block, "track bass acid { insert = lowduck }", "track bass acid {}", 1), "fx lowduck", "// fx lowduck", 1)
	plain := strings.Replace(block, " key_highpass = 100Hz", "", 1)
	base := dynamicEQRows(t, plain, without)
	hp := dynamicEQRows(t, block, without)
	rel := dynamicEQRows(t, strings.Replace(plain, "sidechain = kick", "sidechain = kick dyn_release = 10ms", 1), without)
	t.Logf("30-80 / 150-200 / 275-325 ms: default %.1f %.1f %.1f; key_highpass 100 Hz %.1f %.1f %.1f; dyn_release 10 ms %.1f %.1f %.1f", base[0], base[1], base[2], hp[0], hp[1], hp[2], rel[0], rel[1], rel[2])
	if base[2] > -6 {
		t.Errorf("the default band is %.1f dB at 300 ms; the fixture no longer shows the over-duck (about -6.8)", base[2])
	}
	if math.Abs(hp[2]) > 1 {
		t.Errorf("with key_highpass = 100Hz the band is %.1f dB at 300 ms, want within 1 dB of unity", hp[2])
	}
	if hp[0] > -6 {
		t.Errorf("with key_highpass = 100Hz the band is only %.1f dB down at the hit, want over 6 dB", hp[0])
	}
	if rel[2] > -5 {
		t.Errorf("dyn_release = 10ms alone brings the band to %.1f dB at 300 ms; the manual says it does not help on the default kick", rel[2])
	}
	short := func(s string) string {
		return strings.Replace(s, "track kick drums {}", "track kick drums { bd_decay = 120ms }", 1)
	}
	fast := dynamicEQRows(t, short(strings.Replace(plain, "sidechain = kick", "sidechain = kick dyn_release = 20ms", 1)), short(without))
	if math.Abs(fast[2]) > 1 {
		t.Errorf("a short kick with dyn_release = 20ms is %.1f dB at 300 ms, want within 1 dB of unity", fast[2])
	}
}
