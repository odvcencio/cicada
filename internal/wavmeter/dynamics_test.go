package wavmeter

import "testing"

func negated(x []float64) []float64 {
	out := make([]float64, len(x))
	for i, v := range x {
		out[i] = -v
	}
	return out
}

func wantNil(t *testing.T, name string, got *float64) {
	t.Helper()
	if got != nil {
		t.Fatalf("%s = %v, want null", name, *got)
	}
}

func TestDynamicsBurstPlateau(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		x := sequence(rate, []part{{-20, 1}, {-8, 0.25}, {-20, 1}})
		rep := measure(t, "burst.wav", wavSpec{rate: rate, bits: 32, float: true, channels: [][]float64{x, x}})
		near(t, "max_burst_db", rep.MaxBurstDB, 12, 0.1)
		near(t, "burst_at_seconds", rep.BurstAtSeconds, 1, 0.001)
		near(t, "burst_rms_dbfs", rep.BurstRMSDBFS, -11.0103, 0.001)
	}
}

func TestDynamicsBurstStepAndNulls(t *testing.T) {
	step := sequence(48000, []part{{-20, 1}, {-8, 1.5}})
	rep := measure(t, "step.wav", wavSpec{rate: 48000, bits: 32, float: true, channels: [][]float64{step, step}})
	near(t, "max_burst_db (step)", rep.MaxBurstDB, 0, 0.1)
	if rep.BurstAtSeconds == nil {
		t.Fatal("burst_at_seconds is null for a sustained step")
	}
	flat := sequence(48000, []part{{-20, 1}})
	quiet := sequence(48000, []part{{-53, 1}, {-41, 0.25}, {-53, 1}})
	silent := make([]float64, 48000*2)
	for name, chans := range map[string][][]float64{
		"flat.wav":   {flat, flat},
		"quiet.wav":  {quiet, quiet},
		"silent.wav": {silent, silent},
	} {
		rep := measure(t, name, wavSpec{rate: 48000, bits: 32, float: true, channels: chans})
		wantNil(t, name+" max_burst_db", rep.MaxBurstDB)
		wantNil(t, name+" burst_at_seconds", rep.BurstAtSeconds)
	}
}

func TestDynamicsMonoLoss(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		x := sequence(rate, []part{{-20, 0.5}, {-20, 0.25}, {-20, 0.5}})
		right := append([]float64(nil), x[:rate/2]...)
		right = append(right, negated(x[rate/2:rate/2+rate/4])...)
		right = append(right, x[rate/2+rate/4:]...)
		rep := measure(t, "antiphase.wav", wavSpec{rate: rate, bits: 32, float: true, channels: [][]float64{x, right}})
		near(t, "max_mono_loss_db", rep.MaxMonoLossDB, 120, 0.1)
		near(t, "mono_loss_at_seconds", rep.MonoLossAtSeconds, 0.5, 0.001)
		near(t, "mono_loss_rms_dbfs", rep.MonoLossRMSDBFS, -23.0103, 0.001)
	}
	x := sine(48000, 1, 1000, 0.1, 0, 0)
	for _, tc := range []struct {
		name  string
		chans [][]float64
		want  float64
	}{
		{"centered.wav", [][]float64{x, x}, 0},
		{"antiphase.wav", [][]float64{x, negated(x)}, 120},
	} {
		rep := measure(t, tc.name, wavSpec{rate: 48000, bits: 32, float: true, channels: tc.chans})
		near(t, tc.name+" max_mono_loss_db", rep.MaxMonoLossDB, tc.want, 0)
		if rep.MonoLossAtSeconds == nil {
			t.Fatalf("%s mono_loss_at_seconds is null", tc.name)
		}
	}
	mono := sine(48000, 1, 1000, 0.1, 0, 0)
	short := sine(48000, 0.1, 1000, 0.1, 0, 0)
	silent := make([]float64, 48000)
	for name, chans := range map[string][][]float64{
		"mono.wav":   {mono},
		"silent.wav": {silent, silent},
		"short.wav":  {short, negated(short)},
	} {
		rep := measure(t, name, wavSpec{rate: 48000, bits: 32, float: true, channels: chans})
		wantNil(t, name+" max_mono_loss_db", rep.MaxMonoLossDB)
		wantNil(t, name+" mono_loss_at_seconds", rep.MonoLossAtSeconds)
	}
}

// Neither the region start nor a 50 ms hop lines up with decoder blocks.
// Both formats must report the event relative to the cut, even at the last
// possible window before EOF.
func TestDynamicsAtRegionBoundary(t *testing.T) {
	const rate = 44100
	x := sequence(rate, []part{{-24, .55}, {-12, .25}, {-24, .55}})
	prefix := make([]float64, 131)
	pcm := [][]float64{append(prefix, x...), append(prefix, x...)}
	for name, data := range map[string][]byte{
		"burst.wav":  wavBytes(wavSpec{rate: rate, bits: 24, channels: pcm}),
		"burst.flac": flacBytes(t, rate, 24, pcm),
	} {
		path := writeTemp(t, name, data)
		start, end := int64(len(prefix)), int64(len(pcm[0]))
		r, err := MeasureRegion(path, start, end)
		if err != nil {
			t.Fatal(err)
		}
		near(t, name+" burst", r.MaxBurstDB, 12, 1e-4)
		near(t, name+" time", r.BurstAtSeconds, .55, 1e-6)
		r, err = MeasureRegion(path, start, end-1)
		if err != nil {
			t.Fatal(err)
		}
		wantNil(t, name+" short burst", r.MaxBurstDB)
	}
}
