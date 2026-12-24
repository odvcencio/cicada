package capture

import (
	"math"
	"testing"
)

func TestDriftMeter(t *testing.T) {
	for _, ppm := range []int{-500, 0, 500} {
		var meter DriftMeter
		stamp := Timestamp{Valid: true, Domain: ClockHostMonotonic, Reference: ReferenceFirstFrame}
		b := Block{SampleRate: 48000, Frames: 480, DeviceEpoch: 1, InputTime: stamp, OutputTime: stamp}
		for i := range 1200 {
			b.InputTime.Nano = int64(i) * 1e7
			b.OutputTime.Nano = b.InputTime.Nano + 50e6 + int64(i*ppm*10) + int64(i%2)*3e6
			meter.Observe(b)
			if i == 995 && meter.Snapshot().State != "warming" {
				t.Fatal(meter.Snapshot())
			}
		}
		d := meter.Snapshot()
		if math.Abs(d.PPM-float64(ppm)) > .1 || d.WindowMS != 8000 || (d.State == "drift") != (ppm != 0) {
			t.Fatal(d)
		}
		b.DeviceDropouts++
		meter.Observe(b)
		if meter.Snapshot().State != "warming" {
			t.Fatal("did not reset after dropout")
		}
		b.InputTime.Valid = false
		meter.Observe(b)
		if meter.Snapshot().State != "unavailable" {
			t.Fatal("missing clock reported stable")
		}
		b.InputTime.Valid = true
		if testing.AllocsPerRun(1500, func() { meter.Observe(b) }) != 0 {
			t.Fatal("audio callback allocated")
		}
	}
}
