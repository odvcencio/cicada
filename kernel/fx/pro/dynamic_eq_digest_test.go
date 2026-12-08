//go:build !tinygo

package pro

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"
)

// dynamicEQDigestScene runs a dynamic EQ (a peak band cut by a keyed duck, a
// low shelf boosted by its key, a high shelf cut by its key: the three detector
// shapes all engage) over noise at three
// rates, once through Process and once through ProcessSidechain, and hashes
// every output sample. process builds the filter.
func dynamicEQDigest(build func(rate int, bands [4]DynamicBand) (*DynamicEQ, error)) string {
	sum := sha256.New()
	var word [8]byte
	for _, rate := range []int{44100, 48000, 96000} {
		var bands [4]DynamicBand
		bands[0] = DynamicBand{Band: Band{Enabled: true, Type: Peak, FrequencyHz: 180, Q: 1.1}, DynThreshDB: -50, DynRangeDB: -9}
		bands[1] = DynamicBand{Band: Band{Enabled: true, Type: LowShelf, FrequencyHz: 300, Q: 0.707, GainDB: 1}, DynThreshDB: -42, DynRangeDB: 6}
		bands[2] = DynamicBand{Band: Band{Enabled: true, Type: HighShelf, FrequencyHz: 6000, Q: 0.8, GainDB: 2}, DynThreshDB: -45, DynRangeDB: -6}
		for _, keyed := range []bool{false, true} {
			d, err := build(rate, bands)
			if err != nil {
				panic(err)
			}
			state := uint32(rate) + 7
			for i := 0; i < 30000; i++ {
				// A burst of noise every 6000 frames keys the bands; between
				// bursts the input is quiet, so the release is heard.
				gain := float32(0.004)
				if i%6000 < 1500 {
					gain = 0.25
				}
				l, r := gain*digestNoise(&state), gain*digestNoise(&state)
				var outL, outR float32
				if keyed {
					kl, kr := digestNoise(&state)*gain, digestNoise(&state)*gain
					outL, outR = d.ProcessSidechain(l*0.1, r*0.1, kl, kr)
				} else {
					outL, outR = d.Process(l, r)
				}
				binary.LittleEndian.PutUint32(word[:4], math.Float32bits(outL))
				binary.LittleEndian.PutUint32(word[4:], math.Float32bits(outR))
				sum.Write(word[:])
			}
		}
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// dynamicEQDefaultsDigest is the digest of the dynamic EQ taken from the
// constructor before the attack, release and key filter became settings
// (commit e7b128aa). It is the same on every architecture: the coefficients use
// detmath and every product that feeds a sum is rounded.
const dynamicEQDefaultsDigest = "a1b65a838c722ac41b5ec354ae3253f1cc2192685e5d84892c65dae143b0f2c1"

func TestDynamicEQDefaultsDigestUnchanged(t *testing.T) {
	got := dynamicEQDigest(NewDynamicEQ)
	t.Logf("digest %s", got)
	if got != dynamicEQDefaultsDigest {
		t.Fatalf("digest %s, want %s", got, dynamicEQDefaultsDigest)
	}
	withDefaults := dynamicEQDigest(func(rate int, bands [4]DynamicBand) (*DynamicEQ, error) {
		return NewDynamicEQWith(rate, bands, DefaultDynamicOptions())
	})
	if withDefaults != got {
		t.Fatalf("NewDynamicEQWith(defaults) digest %s differs from NewDynamicEQ %s", withDefaults, got)
	}
}
