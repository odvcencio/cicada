package kernelimage

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/piano"
)

func TestEncodeRefusesStudioReverbAndStudioPiano(t *testing.T) {
	st := fx.DefaultReverbStudioParams()
	st.Mode = fx.ReverbHall
	reverb := fx.DefaultReverbParams()
	reverb.Studio = &st
	cfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
		ReverbB: &reverb,
	}
	cfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid}
	if _, err := Encode(cfg); err == nil || !strings.Contains(err.Error(), "legacy reverb") {
		t.Fatalf("expected studio reverb refusal, got: %v", err)
	}

	pp := piano.DefaultParams()
	pp.Voicing = piano.VoicingConcert
	pianoCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	pianoCfg.Track[0] = engine.TrackConfig{Kind: engine.VoicePiano, Piano: &pp}
	if _, err := Encode(pianoCfg); err == nil || !strings.Contains(err.Error(), "legacy piano") {
		t.Fatalf("expected studio piano refusal, got: %v", err)
	}

	for _, kit := range []drum.StudioKit{drum.KitStudio, drum.KitTrap, drum.KitClub, drum.KitLoFi, drum.KitCinematic} {
		ds := drum.DefaultStudioParams()
		ds.Kit = kit
		drumCfg := engine.Config{
			SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 11, BPMMilli: 120_000,
		}
		drumCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceDrums}
		drumCfg.Track[0].DrumStudio = &ds
		if _, err := Encode(drumCfg); err == nil || !strings.Contains(err.Error(), "legacy drums") {
			t.Fatalf("kit %s: expected studio drums refusal, got: %v", kit, err)
		}
	}

	for _, tc := range []struct {
		name string
		kind engine.VoiceKind
		want string
	}{
		{"plucked", engine.VoicePlucked, "plucked bass/guitar"},
		{"choir", engine.VoiceChoir, "choir"},
		{"wind", engine.VoiceWind, "woodwind"},
		{"orch", engine.VoiceOrch, "orchestral percussion"},
		{"handperc", engine.VoiceHandPerc, "hand percussion"},
		{"analog", engine.VoiceAnalog, "studio analog"},
		{"solo", engine.VoiceSolo, "solo strings"},
	} {
		vCfg := engine.Config{
			SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
		}
		vCfg.Track[0] = engine.TrackConfig{Kind: tc.kind}
		if _, err := Encode(vCfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected refusal containing %q, got: %v", tc.name, tc.want, err)
		}
	}

	comp := fx.DefaultCompParams()
	cs := fx.DefaultCompStudioParams()
	cs.Character = fx.CompVCA
	compCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
		CompMusic: &comp,
	}
	compCfg.CompMusicStudio = &cs
	compCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid}
	if _, err := Encode(compCfg); err == nil || !strings.Contains(err.Error(), "legacy compressor") {
		t.Fatalf("expected studio music comp refusal, got: %v", err)
	}

	chainCompCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	stageComp := engine.TrackEffectConfig{Kind: engine.TrackEffectComp, Comp: &comp}
	stageComp.CompStudio = &cs
	chainCompCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertChain: []engine.TrackEffectConfig{stageComp}}
	if _, err := Encode(chainCompCfg); err == nil || !strings.Contains(err.Error(), "legacy compressor") {
		t.Fatalf("expected studio track comp refusal, got: %v", err)
	}

	drive := fx.DefaultDriveParams()
	ds2 := fx.DefaultDriveStudioParams()
	ds2.Mode = fx.DriveTape
	driveCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	driveCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertDrive: &drive}
	driveCfg.Track[0].DriveStudio = &ds2
	if _, err := Encode(driveCfg); err == nil || !strings.Contains(err.Error(), "legacy drive") {
		t.Fatalf("expected studio single drive refusal, got: %v", err)
	}

	chainDriveCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	stageDrive := engine.TrackEffectConfig{Kind: engine.TrackEffectDrive, Drive: &drive}
	stageDrive.DriveStudio = &ds2
	chainDriveCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertChain: []engine.TrackEffectConfig{stageDrive}}
	if _, err := Encode(chainDriveCfg); err == nil || !strings.Contains(err.Error(), "legacy drive") {
		t.Fatalf("expected studio chain drive refusal, got: %v", err)
	}

	delay := fx.DefaultDelayParams()
	dls := fx.DefaultDelayStudioParams()
	dls.Mode = fx.DelayTape
	delayCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
		DelayA: &delay,
	}
	delayCfg.DelayAStudio = &dls
	delayCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid}
	if _, err := Encode(delayCfg); err == nil || !strings.Contains(err.Error(), "legacy delay") {
		t.Fatalf("expected studio delay refusal, got: %v", err)
	}

	ch := chorus.DefaultParams()
	chs := chorus.DefaultStudioParams()
	chs.Mode = chorus.ModeJuno
	chorusCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	stageChorus := engine.TrackEffectConfig{Kind: engine.TrackEffectChorus, Chorus: &ch}
	stageChorus.ChorusStudio = &chs
	chorusCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertChain: []engine.TrackEffectConfig{stageChorus}}
	if _, err := Encode(chorusCfg); err == nil || !strings.Contains(err.Error(), "legacy chorus") {
		t.Fatalf("expected studio chorus refusal, got: %v", err)
	}

	amp := ampcab.DefaultParams()
	amps := ampcab.DefaultStudioParams()
	amps.Model = ampcab.AmpTwin
	ampCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	stageAmp := engine.TrackEffectConfig{Kind: engine.TrackEffectAmpCab, AmpCab: &amp}
	stageAmp.AmpCabStudio = &amps
	ampCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertChain: []engine.TrackEffectConfig{stageAmp}}
	if _, err := Encode(ampCfg); err == nil || !strings.Contains(err.Error(), "legacy ampcab") {
		t.Fatalf("expected studio ampcab refusal, got: %v", err)
	}

	band := pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 0}
	eqs := pro.DefaultEQStudioParams()
	eqs.Character = pro.EQPultec
	eqs.Punch = 0.5
	eqCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	stageEQ := engine.TrackEffectConfig{Kind: engine.TrackEffectEQ, EQ: &band}
	stageEQ.EQStudio = &eqs
	eqCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertChain: []engine.TrackEffectConfig{stageEQ}}
	if _, err := Encode(eqCfg); err == nil || !strings.Contains(err.Error(), "legacy EQ") {
		t.Fatalf("expected studio EQ refusal, got: %v", err)
	}

	ph := pro.DefaultPhaserParams()
	ph.Enabled = true
	phs := pro.DefaultPhaserStudioParams()
	phs.Mode = pro.PhaserBiPhase
	phs.Warmth = 0.4
	phaserCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	stagePhaser := engine.TrackEffectConfig{Kind: engine.TrackEffectPhaser}
	stagePhaser.Phaser = &ph
	stagePhaser.PhaserStudio = &phs
	phaserCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertChain: []engine.TrackEffectConfig{stagePhaser}}
	if _, err := Encode(phaserCfg); err == nil || !strings.Contains(err.Error(), "legacy phaser") {
		t.Fatalf("expected studio phaser refusal, got: %v", err)
	}

	lims := pro.DefaultLimiterStudioParams()
	lims.Mode = pro.LimiterPunch
	lims.Clip = 0.3
	limiterCfg := engine.Config{
		SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120_000,
	}
	limiterCfg.MasterLimiterStudio = &lims
	limiterCfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid}
	if _, err := Encode(limiterCfg); err == nil || !strings.Contains(err.Error(), "legacy limiter") {
		t.Fatalf("expected studio limiter refusal, got: %v", err)
	}
}

func TestEncodeRefusesStudioExciterAndSoloControls(t *testing.T) {
	for _, id := range []kernel.ParamID{kernel.ParamSoloPitchBend, kernel.ParamSoloGlide} {
		if !strings.Contains(PortableControlRefusal(id), "natively") {
			t.Fatalf("no native playback guidance for parameter %d", id)
		}
	}
	drive := fx.DefaultDriveParams()
	studio := fx.DefaultDriveStudioParams()
	studio.Mode = fx.DriveExciter
	cfg := engine.Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120000}
	cfg.Track[0] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertDrive: &drive}
	cfg.Track[0].DriveStudio = &studio
	if _, err := Encode(cfg); err == nil || !strings.Contains(err.Error(), "legacy drive") {
		t.Fatalf("exciter was not refused: %v", err)
	}
}
