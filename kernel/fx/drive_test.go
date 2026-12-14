package fx

import (
	"fmt"
	"math"
	"math/cmplx"
	"testing"
)

func TestDriveParamsAndLatency(t *testing.T) {
	if _, err := NewDrive(22_050); err == nil {
		t.Fatal("accepted unsupported sample rate")
	}
	drive, err := NewDrive(48_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []DriveParams{
		{Shape: driveShapes, ToneHz: 12_000, Mix: 1},
		{Shape: Soft, GainDB: 37, ToneHz: 12_000, Mix: 1},
		{Shape: Soft, GainDB: math.NaN(), ToneHz: 12_000, Mix: 1},
		{Shape: Soft, ToneHz: 999, Mix: 1},
		{Shape: Soft, ToneHz: 12_000, Mix: 1.01},
	} {
		if err := drive.SetParams(bad); err == nil {
			t.Fatalf("accepted invalid parameters %+v", bad)
		}
	}
	params := DefaultDriveParams()
	params.Mix = 0
	if err := drive.SetParams(params); err != nil {
		t.Fatal(err)
	}
	drive.Reset()
	const wantLatency = 21
	if got := drive.LatencyFrames(); got != wantLatency {
		t.Fatalf("drive latency %d frames, want %d", got, wantLatency)
	}
	for i := 0; i < 30; i++ {
		input := float32(0)
		if i == 0 {
			input = .75
		}
		left, right := drive.Process(input, -input)
		if i == wantLatency {
			if left != .75 || right != -.75 {
				t.Fatalf("dry impulse arrived as (%g, %g)", left, right)
			}
		} else if left != 0 || right != 0 {
			t.Fatalf("dry impulse leaked at frame %d: (%g, %g)", i, left, right)
		}
	}
}

func TestDriveReferenceLevelAndStereo(t *testing.T) {
	const rate = 48_000
	const amplitude = 0.251188643150958
	inputRMS := amplitude / math.Sqrt2
	for _, shape := range []DriveShape{Soft, Hard, Fold, Diode} {
		for _, gain := range []float64{0, 18, 36} {
			drive, err := NewDrive(rate)
			if err != nil {
				t.Fatal(err)
			}
			params := DriveParams{Shape: shape, GainDB: gain, ToneHz: 20_000, Mix: 1}
			if err := drive.SetParams(params); err != nil {
				t.Fatal(err)
			}
			drive.Reset()
			var leftPower, rightPower float64
			for i := 0; i < rate; i++ {
				input := float32(amplitude * math.Sin(2*math.Pi*1_000*float64(i)/rate))
				left, right := drive.Process(input, -input)
				if i >= rate/2 {
					leftPower += float64(left) * float64(left)
					rightPower += float64(right) * float64(right)
				}
			}
			leftRMS := math.Sqrt(leftPower / (rate / 2))
			rightRMS := math.Sqrt(rightPower / (rate / 2))
			if math.Abs(20*math.Log10(leftRMS/inputRMS)) > 3 {
				t.Errorf("shape %d gain %g: left RMS %g, input %g", shape, gain, leftRMS, inputRMS)
			}
			if math.Abs(leftRMS-rightRMS) > inputRMS*.12 {
				t.Errorf("shape %d gain %g: asymmetry exceeds 12%% (%g vs %g)", shape, gain, leftRMS, rightRMS)
			}
		}
	}
}

func TestDriveShapeSwitchAndFault(t *testing.T) {
	drive, _ := NewDrive(48_000)
	for i := 0; i < 1_000; i++ {
		drive.Process(.25, .25)
	}
	before, _ := drive.Process(.25, .25)
	params := drive.Params()
	params.Shape = Hard
	params.GainDB = 24
	if err := drive.SetParams(params); err != nil {
		t.Fatal(err)
	}
	first, _ := drive.Process(.25, .25)
	if math.Abs(float64(first-before)) > .05 {
		t.Fatalf("shape/gain change clicked: %g -> %g", before, first)
	}
	for i := 0; i < 2_000; i++ {
		left, right := drive.Process(.25, -.25)
		if !finite(float64(left)) || !finite(float64(right)) {
			t.Fatal("nonfinite drive output")
		}
	}
	if _, _ = drive.Process(float32(math.NaN()), 0); !drive.Fault() {
		t.Fatal("nonfinite input did not fault")
	}
	left, right := drive.Process(.25, .25)
	if left != 0 || right != 0 {
		t.Fatal("faulted drive emitted audio")
	}
	drive.Reset()
	if drive.Fault() {
		t.Fatal("reset retained fault")
	}
}

func TestDriveOversamplingRejectsAlias(t *testing.T) {
	const rate = 48_000
	const start, count = 1_000, 4_800
	for _, shape := range []DriveShape{Soft, Hard, Fold, Diode} {
		t.Run(fmt.Sprint(shape), func(t *testing.T) {
			drive, _ := NewDrive(rate)
			if err := drive.SetParams(DriveParams{Shape: shape, GainDB: 18, ToneHz: 20_000, Mix: 1}); err != nil {
				t.Fatal(err)
			}
			drive.Reset()
			pre, post := math.Pow(10, 18.0/20), drive.post[shape]
			var actualAlias, naiveAlias, actualTone, naiveTone complex128
			for frame := 0; frame < start+count; frame++ {
				input := .251188643150958 * math.Sin(2*math.Pi*9_000*float64(frame)/rate)
				output, _ := drive.Process(float32(input), 0)
				if frame < start {
					continue
				}
				// The fifth harmonic of 9 kHz folds to 3 kHz at 48 kHz.
				// Normalize each result by its fundamental: turning down the
				// effect or its tone filter cannot masquerade as alias rejection.
				alias := cmplx.Rect(1, -2*math.Pi*3_000*float64(frame)/rate)
				tone := cmplx.Rect(1, -2*math.Pi*9_000*float64(frame)/rate)
				naive := shapeSample(shape, input*pre) * post
				actualAlias += complex(float64(output), 0) * alias
				naiveAlias += complex(naive, 0) * alias
				actualTone += complex(float64(output), 0) * tone
				naiveTone += complex(naive, 0) * tone
			}
			actual := cmplx.Abs(actualAlias) / cmplx.Abs(actualTone)
			naive := cmplx.Abs(naiveAlias) / cmplx.Abs(naiveTone)
			rejection := 20 * math.Log10(naive/actual)
			t.Logf("shape %d: fundamental-matched 3kHz alias %.2fdBc; rejection versus base-rate %.2fdB", shape, 20*math.Log10(actual), rejection)
			if rejection < 20 {
				t.Fatalf("alias rejection %.2fdB, want at least 20dB", rejection)
			}
		})
	}
}

func TestDriveDoesNotAllocate(t *testing.T) {
	drive, _ := NewDrive(48_000)
	if count := testing.AllocsPerRun(1_000, func() { drive.Process(.25, -.25) }); count != 0 {
		t.Fatalf("drive process allocated %g times", count)
	}
}

func TestDriveStaticShapeBitIdentical(t *testing.T) {
	const rate = 48_000
	for _, shape := range []DriveShape{Soft, Hard, Fold, Diode} {
		full, err := NewDrive(rate)
		if err != nil {
			t.Fatal(err)
		}
		static, err := NewDrive(rate)
		if err != nil {
			t.Fatal(err)
		}
		params := DriveParams{Shape: shape, GainDB: 18, ToneHz: 12_000, Mix: 1}
		if err := full.SetParamsImmediate(params); err != nil {
			t.Fatal(err)
		}
		if err := static.SetParamsImmediate(params); err != nil {
			t.Fatal(err)
		}
		static.SetStaticShape(true)
		if !static.StaticShape() || !static.staticFastPath() {
			t.Fatalf("shape %d: static fast path not engaged", shape)
		}
		full.Reset()
		static.Reset()
		if static.LatencyFrames() != 21 {
			t.Fatalf("shape %d: static latency %d want 21", shape, static.LatencyFrames())
		}
		for i := 0; i < 6000; i++ {
			var inL, inR float32
			if i < 250 || i > 400 {
				inL = float32(0.6 * math.Sin(2*math.Pi*440*float64(i)/rate))
				inR = float32(0.4 * math.Sin(2*math.Pi*660*float64(i)/rate+0.3))
			}
			wantL, wantR := full.Process(inL, inR)
			gotL, gotR := static.Process(inL, inR)
			if math.Float32bits(gotL) != math.Float32bits(wantL) || math.Float32bits(gotR) != math.Float32bits(wantR) {
				t.Fatalf("shape %d frame %d: static (%g,%g) != full (%g,%g)",
					shape, i, gotL, gotR, wantL, wantR)
			}
		}
		if static.Fault() || full.Fault() {
			t.Fatalf("shape %d: unexpected fault static=%v full=%v", shape, static.Fault(), full.Fault())
		}
	}
}

func TestDriveStaticShapeGatingAndNoAlloc(t *testing.T) {
	drive, _ := NewDrive(48_000)
	drive.SetStaticShape(true)
	params := DriveParams{Shape: Hard, GainDB: 12, ToneHz: 12_000, Mix: 0.5}
	if err := drive.SetParamsImmediate(params); err != nil {
		t.Fatal(err)
	}
	if drive.staticFastPath() {
		t.Fatal("static fast path engaged below Mix 1")
	}
	params.Mix = 1
	if err := drive.SetParamsImmediate(params); err != nil {
		t.Fatal(err)
	}
	drive.Reset()
	if !drive.staticFastPath() {
		t.Fatal("static fast path not engaged at Mix 1 with fixed shape")
	}
	if count := testing.AllocsPerRun(1_000, func() { drive.Process(.25, -.25) }); count != 0 {
		t.Fatalf("static drive process allocated %g times", count)
	}
	drive.SetStaticShape(false)
	if drive.StaticShape() {
		t.Fatal("static shape still reported after disengaging")
	}
}

var benchmarkDriveOutput float32

func BenchmarkDriveProcess(b *testing.B) {
	drive, _ := NewDrive(48_000)
	params := DriveParams{Shape: Hard, GainDB: 18, ToneHz: 12_000, Mix: 1}
	drive.SetParams(params)
	drive.Reset()
	var output float32
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		output, _ = drive.Process(.25, -.25)
	}
	benchmarkDriveOutput = output
}
