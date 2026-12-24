package main

import (
	"fmt"
	"strconv"

	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
)

type audioProfile struct {
	ID        string  `json:"profile_id"`
	Input     string  `json:"input"`
	Output    string  `json:"output"`
	Rate      int     `json:"rate"`
	InputRate int     `json:"input_rate"`
	Buffer    int     `json:"buffer"`
	Period    int     `json:"period"`
	Offset    float64 `json:"offset_ms"`
	Spread    float64 `json:"spread_ms"`
}

type audioCalibration struct {
	Schema     string         `json:"schema"`
	Route      audioProfile   `json:"route"`
	Active     *audioProfile  `json:"active"`
	Profiles   []audioProfile `json:"profiles"`
	Persistent bool           `json:"persistent"`
	Manual     float64        `json:"manual_ms"`
	Check      *struct {
		Drift  bool    `json:"drift"`
		Change float64 `json:"change_ms"`
	} `json:"check"`
	Clock struct {
		State  string  `json:"state"`
		Change float64 `json:"change_ms"`
		Window int     `json:"window_ms"`
	} `json:"clock_drift"`
}

func (c audioCalibration) checkText() string {
	if c.Check == nil {
		return "No recent loopback check."
	}
	verdict := "Timing matches the saved profile."
	if c.Check.Drift {
		verdict = "Timing or buffer changed. Calibrate again before recording."
	}
	return fmt.Sprintf("%s Difference %+.2f ms. Saved offset unchanged.", verdict, c.Check.Change)
}
func (p audioProfile) label() string {
	return fmt.Sprintf("%s → %s · %g → %g kHz · %d frames requested", p.Input, p.Output, float64(p.InputRate)/1000, float64(p.Rate)/1000, p.Buffer)
}

func (c audioCalibration) controls(csrf, revision, returnTo string, disabled bool) []gosx.Node {
	form := func(mode, id, label string, blocked bool) gosx.Node {
		return ui.Form(ui.FormProps{Action: "/__actions/audio-calibrate", CSRF: csrf, Revision: revision, ReturnTo: returnTo, Class: "action-form"},
			ui.HiddenField(ui.HiddenFieldProps{Name: "mode", Value: mode}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "profile_id", Value: id}),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("disabled", blocked)), gosx.Text(label)))
	}
	para := func(text string) gosx.Node { return gosx.El("p", gosx.Text(text)) }
	nodes := []gosx.Node{gosx.El("h3", gosx.Text("Loopback latency calibration"))}
	if c.Schema == "" {
		return append(nodes, para("Connect a line output to the first line input with a loopback cable."), form("", "", "Measure loopback latency", disabled))
	}
	if c.Route.ID != "" {
		nodes = append(nodes, gosx.El("strong", gosx.Text(c.Route.label())))
		details := "No active calibration profile."
		if c.Active != nil {
			details = fmt.Sprintf("Active correction %+.2f ms · %d frames granted · %.2f ms spread", c.Active.Offset, c.Active.Period, c.Active.Spread)
		}
		if c.Manual != 0 {
			details = fmt.Sprintf("Manual correction %+.2f ms overrides saved profiles.", c.Manual)
		}
		nodes = append(nodes, para(details), para("Mute monitoring and connect a line output to input 1 with a loopback cable. Calibration plays three short probes and replaces the correction for this pair. Checking plays one probe and keeps the saved value."))
		buttons := []gosx.Node{form("auto", c.Route.ID, "Calibrate this pair", disabled)}
		for _, p := range c.Profiles {
			if p.ID == c.Route.ID {
				buttons = append(buttons, form("check", p.ID, "Check timing", disabled))
				break
			}
		}
		nodes = append(nodes, gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), gosx.Fragment(buttons...)))
		if c.Check != nil {
			nodes = append(nodes, para(c.checkText()))
		}
		switch c.Clock.State {
		case "warming":
			nodes = append(nodes, para("Measuring input timing over ten seconds."))
		case "stable", "drift":
			nodes = append(nodes, para(fmt.Sprintf("Clock timing %s · %+.3f ms over %.1f s", c.Clock.State, c.Clock.Change, float64(c.Clock.Window)/1000)))
		default:
			nodes = append(nodes, para("Live drift needs running input and output clocks."))
		}
	} else {
		nodes = append(nodes, para("Select a native input and output to calibrate."))
	}
	if len(c.Profiles) > 0 {
		saved := []gosx.Node{gosx.El("summary", gosx.Text("Calibration profiles ("+strconv.Itoa(len(c.Profiles))+")"))}
		for _, p := range c.Profiles {
			saved = append(saved, gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), para(fmt.Sprintf("%s · %+.2f ms", p.label(), p.Offset)), form("forget", p.ID, "Forget profile", false)))
		}
		nodes = append(nodes, gosx.El("details", gosx.Fragment(saved...)))
	}
	return nodes
}
