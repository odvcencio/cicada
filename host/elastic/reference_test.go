package elastic

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

// Two unrelated interleaved channels exercise both correlation paths. Use
// integer samples so the reference includes no platform-specific tone generator.
func TestWarpStereoReference(t *testing.T) {
	const rate = 44100
	m := warp.Map{{}, {Source: 18021, Target: 3801}, {Source: 72613, Target: 154122}, {Source: 88200, Target: 168001}}
	read := func(_ context.Context, at int64, l, r []float32) error {
		for i := range l {
			frame := at + int64(i)
			l[i] = float32(550-absFrame(frame%2200-1100)) / 1500
			r[i] = float32(390-absFrame(frame%1560-780)) / 1000
			if frame >= 48000 {
				l[i] += float32((frame*191)%817-408) / 4000
			}
			if frame%13311 == 2099 {
				r[i] = -.9
			}
		}
		return nil
	}
	sum := sha256.New()
	block := make([]byte, rate*8/100)
	err := Warp(t.Context(), rate, m, read, func(_ context.Context, _ int64, l, r []float32) error {
		for i := range l {
			binary.LittleEndian.PutUint32(block[8*i:], math.Float32bits(l[i]))
			binary.LittleEndian.PutUint32(block[8*i+4:], math.Float32bits(r[i]))
		}
		_, err := sum.Write(block[:8*len(l)])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%x", sum.Sum(nil))
	if got != "e7d8e6a1ff72e57bdfca0239100ab64b3c977e5256b5f61349fa4c35b8e10b8a" {
		t.Fatalf("stereo alignment changed: %s", got)
	}
}

func absFrame(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}
