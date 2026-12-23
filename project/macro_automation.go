package project

import (
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

// MacroPath addresses one knob, independent of its destinations.
func MacroPath(name string) string { return "macro." + name }

// Keep the virtual controls distinct from global parameters in edit plans
// and duplicate checks. They never enter the engine as parameter IDs.
const macroBase kernel.ParamID = 0xff00

// ResolveAutomationPath also accepts a declared macro in a curve. An actual
// track or effect called macro retains its existing parameter addresses.
func ResolveAutomationPath(p *Project, path string) (ResolvedParam, error) {
	r, err := ResolveParameterPath(p, path)
	if err == nil || p == nil || p.Live == nil || !strings.HasPrefix(path, "macro.") {
		return r, err
	}
	for i, m := range p.Live.Macros {
		if path == MacroPath(m.Name) && i < 16 {
			return ResolvedParam{Path: path, OwnerKind: "macro", Owner: m.Name, Track: 255, ID: macroBase + kernel.ParamID(i),
				Descriptor: paramdefs.Descriptor{
					ID: path, Path: path, Scope: "macro", Unit: "unit", Max: 1, Curve: "linear",
					Default: m.Default, DisplayStep: .001, Live: true, Automatable: true,
				}}, nil
		}
	}
	return r, err
}

func automationControl(r ResolvedParam, tick int64, bits uint32) cmd.Command {
	c := cmd.Command{Op: cmd.OpSetParam, Track: r.Track, Index: uint16(r.ID), Arg0: bits, Tick: tick}
	if r.OwnerKind == "macro" {
		c.Op, c.Index = cmd.OpSetMacro, uint16(r.ID-macroBase)
	}
	return c
}
