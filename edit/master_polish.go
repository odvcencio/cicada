package edit

import (
	"encoding/json"
	"fmt"
)

// MasterPolish inserts gentle three-band compression, parallel high-band
// excitation and M/S width with mono bass before the first master limiter.
// It adds three editable inserts in one step. The exciter needs the native engine.
//
// Example: {"kind":"masterpolish","name":"finish"}
type MasterPolish struct {
	Name string `json:"name" cicada:"required"` // prefix for the new _bands, _exciter and _width effects, up to 56 characters
}

func (MasterPolish) Kind() string { return "masterpolish" }

func init() {
	Register("masterpolish", func() Intent { return &MasterPolish{} })
	Handle("masterpolish", masterPolish)
}

func masterPolish(ctx *Context, intent Intent) error {
	prefix := intent.(*MasterPolish).Name
	if !ValidMixerIdentifier(prefix) || len(prefix) > 56 {
		return refuse("invalid_name", "name", "choose a master chain prefix of up to 56 characters")
	}
	if ctx.Options.CaptureGuard != nil {
		if err := ctx.Options.CaptureGuard(); err != nil {
			return err
		}
	}
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(ds) {
		return fmt.Errorf("score must validate before adding master inserts")
	}
	stages := []struct{ suffix, kind, settings string }{
		{"_bands", "multiband", `{"low_xover":"120Hz","high_xover":"3000Hz","ratio":1.5,"upward":0,"low_thresh":"-18dB","mid_thresh":"-18dB","high_thresh":"-21dB","attack":"25ms","release":"150ms","low_gain":"0dB","mid_gain":"0dB","high_gain":"0dB","mix":1}`},
		{"_exciter", "drive", `{"mode":"exciter","gain":"12dB","tone":"18000Hz","mix":0.15}`},
		{"_width", "width", `{"amount":1.08,"bass_mono":"120Hz","mono_guard":"3dB"}`},
	}
	chain := insertChain(paramValue(score.Master, "insert"))
	if len(chain)+len(stages) > MaxMasterInserts {
		return refuse("insert_chain_full", "name", "master polish needs three free master insert slots")
	}
	before := ""
	for _, name := range chain {
		if fx := FindNotationEffect(score, name); fx != nil && fx.Kind == "limiter" {
			before = name
			break
		}
	}
	for _, stage := range stages {
		name := prefix + stage.suffix
		if mixerNameTaken(score, name) {
			return refuse("name_taken", "name", "%s is in use, choose another prefix", name)
		}
		in := &AddEffect{Name: name, EffectKind: stage.kind, InsertOn: "master", Before: before}
		if err := json.Unmarshal([]byte(stage.settings), &in.Settings); err != nil {
			return err
		}
		if err := addEffect(ctx, in); err != nil {
			return err
		}
	}
	ctx.SetLabel("Master · added " + prefix + " polish")
	return nil
}
