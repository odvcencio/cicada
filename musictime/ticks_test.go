package musictime

import (
	"math/big"
	"strconv"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

func TestCommonMusicalTicksDoNotAllocate(t *testing.T) {
	meter := seq.MeterMap{}
	for _, tc := range []struct {
		text     string
		position bool
		want     int64
	}{
		{"0ticks", true, 0},
		{"9007199254740991ticks", true, 1<<53 - 1},
		{"240ticks", false, 240},
		{"3bars", false, 3 * meter.BarTicks(0)},
		{"@2.1.1", true, meter.BarStart(1)},
		{"1/16", false, seq.TicksPerWhole / 16},
		{"1/8.", false, seq.TicksPerWhole * 3 / 16},
		{"1/8t", false, seq.TicksPerWhole / 12},
	} {
		var got int64
		var err error
		allocs := testing.AllocsPerRun(100, func() {
			got, err = MusicalTicks(meter, tc.text, tc.position)
		})
		if err != nil || got != tc.want || allocs != 0 {
			t.Errorf("%s = %d, %v, %g allocations; want %d without allocation", tc.text, got, err, allocs, tc.want)
		}
	}
}

func FuzzExactDivisionTicks(f *testing.F) {
	f.Add(uint64(1), uint64(8), byte(2))
	f.Add(uint64(1), uint64(7), byte(0))
	f.Add(uint64(1<<53-1), uint64(1<<53-1), byte(1))
	f.Add(^uint64(0), uint64(1), byte(3))
	f.Fuzz(func(t *testing.T, n, d uint64, kind byte) {
		suffix := [...]string{"", ".", "t", "T"}[kind%4]
		text := strconv.FormatUint(n, 10) + "/" + strconv.FormatUint(d, 10) + suffix
		got, err := MusicalTicks(seq.MeterMap{}, text, false)
		r, parseErr := ParseDivision(text)
		if parseErr != nil {
			if err == nil || err.Error() != parseErr.Error() {
				t.Fatalf("%s gave %v, want %v", text, err, parseErr)
			}
			return
		}
		r.Mul(r, big.NewRat(seq.TicksPerWhole, 1))
		valid := r.Sign() > 0 && r.IsInt() && r.Num().BitLen() <= 53
		if valid != (err == nil) || valid && got != r.Num().Int64() {
			t.Fatalf("%s gave %d, %v for %s ticks", text, got, err, r)
		}
	})
}
