//go:build !tinygo || band

package kernelimage

import (
	"math"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/spatial"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
	"m31labs.dev/cicada/kernel/voice/sample"
)

// bandDecodeEnabled marks this build as a band-capable decoder: the header
// mask admits BandSubstrateFlag and the band records below are read.
const bandDecodeEnabled = true

const bandImageFlags = BandSubstrateFlag
const bandSamplerFlags = SamplerExpressionFlag

func readPackTaps(r *reader, voices byte, err error) (byte, int, error) {
	taps := byte(0)
	if err == nil && voices&packTapsFlag != 0 {
		voices &^= packTapsFlag
		taps, err = r.byte()
		if err == nil && (taps == 0 || !sample.ValidFilterTaps(int(taps))) {
			err = imageError("invalid pack filter family")
		}
	}
	return voices, int(taps), err
}

func readExternalPackPCM(r *reader, region *sample.Region, rate, frames uint32, stereo byte) error {
	id, err := r.u64()
	if err != nil || frames == 0 || frames > 1<<24 || ExternalPCM == nil {
		return imageError("invalid external pack PCM")
	}
	left, right, ok := ExternalPCM(id, int(rate), int(frames), stereo == 3)
	if !ok || len(left) != int(frames) || (stereo == 3) != (len(right) > 0) {
		return imageError("external pack PCM is missing from the sample bank")
	}
	region.SampleRate, region.Left, region.Right = int(rate), left, right
	return nil
}

func readKitSamplerLane(r *reader, version, reserved uint16, kitPacks *[]*engine.PackFactory, binding *engine.KitLaneBinding) error {
	if reserved&PackCapability == 0 || version < UnifiedImageVersion {
		return imageError("sampler kit lane requires the pack capability")
	}
	index, err := r.byte()
	if err != nil || int(index) > len(*kitPacks) || int(index) >= int(drum.LaneCount) {
		return imageError("invalid kit pack index")
	}
	fresh, err := r.byte()
	if err != nil || fresh > 1 || (fresh == 1) != (int(index) == len(*kitPacks)) {
		return imageError("invalid kit pack flag")
	}
	if fresh == 1 {
		pack, err := readPack(r)
		if err != nil {
			return err
		}
		*kitPacks = append(*kitPacks, pack)
	}
	binding.Pack = (*kitPacks)[index]
	if binding.SampleNote, err = r.byte(); err != nil || binding.SampleNote > 127 {
		return imageError("invalid kit sample note")
	}
	if binding.SampleLevelDB, err = r.f64(); err != nil {
		return err
	}
	if binding.SamplePan, err = r.f64(); err != nil {
		return err
	}
	return nil
}

// readBandKitLane reads one battery kit lane: role, level, pan and the roll
// flag, exactly as the band encode writes them.
func readBandKitLane(r *reader, version uint16, binding *engine.KitLaneBinding) error {
	if version < UnifiedImageVersion {
		return imageError("battery kit lane requires image version 15")
	}
	role, err := r.byte()
	if err != nil || modeledkit.BandDrumRole(role) >= modeledkit.BandDrumCount {
		return imageError("invalid battery drum role")
	}
	binding.BatteryRole = modeledkit.BandDrumRole(role)
	if binding.BatteryLevelDB, err = r.f64(); err != nil {
		return err
	}
	if binding.BatteryPan, err = r.f64(); err != nil {
		return err
	}
	roll, err := r.byte()
	if err != nil || roll > 1 {
		return imageError("invalid battery roll flag")
	}
	binding.BatteryRollEnabled = roll == 1
	if math.IsNaN(binding.BatteryLevelDB) || math.IsInf(binding.BatteryLevelDB, 0) || math.IsNaN(binding.BatteryPan) || math.IsInf(binding.BatteryPan, 0) {
		return imageError("invalid battery level or pan")
	}
	return nil
}

// readBandBrassTrack reads one brass-section track record: profile, desks,
// spread, correlation rho, rank group, dynamic, then the attack-pack flag
// and the pack itself when present. The pack flows through readPack, so an
// external attack pack resolves through ExternalPCM like every other pack.
func readBandBrassTrack(r *reader, version uint16, spec *engine.TrackConfig) error {
	if version < UnifiedImageVersion {
		return imageError("brass section voice requires image version 15")
	}
	brass := &engine.BrassSectionConfig{}
	var err error
	if brass.Profile, err = r.byte(); err != nil {
		return err
	}
	if brass.Desks, err = r.byte(); err != nil {
		return err
	}
	if brass.Spread, err = r.f32(); err != nil {
		return err
	}
	if brass.CorrelationRho, err = r.f32(); err != nil {
		return err
	}
	if brass.RankGroup, err = r.byte(); err != nil {
		return err
	}
	if brass.RankGroup > 3 {
		return imageError("invalid brass rank group")
	}
	if brass.Dynamic, err = r.byte(); err != nil {
		return err
	}
	hasPack, err := r.byte()
	if err != nil || hasPack > 1 {
		return imageError("invalid brass attack pack flag")
	}
	if hasPack == 1 {
		pack, err := readPack(r)
		if err != nil {
			return err
		}
		brass.AttackPack = pack
	}
	spec.Brass = brass
	return nil
}

// readBandChimeTrack reads one band-chime track record: the rank group the
// chimes feed on the band stage.
func readBandChimeTrack(r *reader, version uint16, spec *engine.TrackConfig) error {
	if version < UnifiedImageVersion {
		return imageError("band chime voice requires image version 15")
	}
	rank, err := r.byte()
	if err != nil || rank > 3 {
		return imageError("invalid band chime rank group")
	}
	spec.Brass = &engine.BrassSectionConfig{RankGroup: rank}
	return nil
}

// readBandStage reads the appended BandStage table: an enabled byte, and
// when enabled the four seats, the field config and the drive latency.
func readBandStage(r *reader, cfg *engine.Config) error {
	enabled, err := r.byte()
	if err != nil || enabled > 1 {
		return imageError("invalid band stage flag")
	}
	if enabled == 0 {
		cfg.BandStage = nil
		return nil
	}
	stage := &engine.BandStageConfig{Enabled: true}
	for i := range stage.Seats {
		seat := &stage.Seats[i]
		group, err := r.byte()
		if err != nil || int(group) >= int(spatial.RankGroupCount) {
			return imageError("invalid band stage seat group")
		}
		seat.Group = spatial.RankGroup(group)
		if seat.DistanceMeters, err = r.f64(); err != nil {
			return err
		}
		if seat.Pan, err = r.f64(); err != nil {
			return err
		}
		if seat.BellAngleDeg, err = r.f64(); err != nil {
			return err
		}
		mute, err := r.byte()
		if err != nil || mute > 1 {
			return imageError("invalid band stage seat mute flag")
		}
		seat.ExplicitMute = mute == 1
		if seat.EarlyGain, err = r.f64(); err != nil {
			return err
		}
		if seat.HighShelfDB, err = r.f64(); err != nil {
			return err
		}
	}
	view, err := r.byte()
	if err != nil || view > 2 {
		return imageError("invalid band stage field view")
	}
	stage.Field.View = spatial.FieldView(view)
	for _, value := range []*float64{&stage.Field.DistanceMeters, &stage.Field.StandReturnGain, &stage.Field.LateDecaySec, &stage.Field.LateDampHz, &stage.Field.Width} {
		if *value, err = r.f64(); err != nil {
			return err
		}
		if math.IsNaN(*value) || math.IsInf(*value, 0) {
			return imageError("invalid band stage field value")
		}
	}
	latency, err := r.u32()
	if err != nil {
		return err
	}
	stage.DriveLatencyFrames = int(latency)
	cfg.BandStage = stage
	return nil
}
