//go:build tinygo && trackfx

package engine

type trackEffectStageExtra struct{}

func (s *trackEffectStage) initExtraStage(p TrackEffectConfig, rate int, bpmMilli int64) error {
	return nil
}

func (s *trackEffectStage) processExtraStage(l, r float32) (float32, float32, bool, bool) {
	return l, r, false, false
}

func (s *trackEffectStage) processExtraStageWithSidechain(l, r float32, _ func(int) (float32, float32)) (float32, float32, bool, bool) {
	return l, r, false, false
}

func (s *trackEffectStage) resetExtraStage() {}

func (s *trackEffectStage) setTempoExtraStage(bpmMilli int64) error { return nil }

func (s *trackEffectStage) initCompKey(p TrackEffectConfig, rate int) error { return nil }

func (s *trackEffectStage) filterCompKey(l, r float32) (float32, float32) { return l, r }
