//go:build !tinygo

package clap

import (
	"fmt"
	"math"
	"slices"

	"m31labs.dev/cicada/host/claphost"
	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// MacroBinding belongs to one running slot. It never names a binary or device.
type MacroBinding struct {
	Macro   string  `json:"macro"`
	ParamID uint32  `json:"param_id"`
	From    float64 `json:"from"`
	To      float64 `json:"to"`
	Curve   string  `json:"curve"`
	base    float64
}

func (b MacroBinding) Value(x float64) float64 {
	if x <= 0 {
		return b.From
	}
	if x >= 1 {
		return b.To
	}
	if b.Curve == "exp" {
		return detmath.Exp(float64(detmath.Log(b.From)*(1-x)) + float64(detmath.Log(b.To)*x))
	}
	return float64(b.From*(1-x)) + float64(b.To*x)
}

func (b MacroBinding) Validate(p claphost.ParameterInfo) error {
	if b.Macro == "" || p.ID != b.ParamID || !p.Automatable || p.Hidden || p.Bypass || p.ReadOnly || p.Stepped || p.Enum {
		return fmt.Errorf("choose a continuous automatable plugin parameter")
	}
	if !(p.Min <= b.From && b.From <= p.Max && p.Min <= b.To && b.To <= p.Max) || b.From == b.To || math.IsInf(b.From, 0) || math.IsInf(b.To, 0) {
		return fmt.Errorf("choose distinct endpoints in %g..%g", p.Min, p.Max)
	}
	if b.Curve != "linear" && (b.Curve != "exp" || b.From <= 0 || b.To <= 0) {
		return fmt.Errorf("choose linear, or exp with positive endpoints")
	}
	return nil
}

func (s *Slot) MacroBindings() []MacroBinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.macroBindings)
}

func (s *Slot) bindingLocked(id uint32) int {
	return slices.IndexFunc(s.macroBindings, func(b MacroBinding) bool { return b.ParamID == id })
}

// BindMacros installs the entire set or nothing. Preserve the manual setting
// for both unbind and the case where an edit removes the named macro.
func (s *Slot) BindMacros(bindings []MacroBinding, catalog []claphost.ParameterInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(bindings) == 0 || len(bindings)+len(s.macroBindings) > claphost.MaxAutomationLanes {
		return fmt.Errorf("choose between one and %d bindings per slot", claphost.MaxAutomationLanes)
	}
	next := slices.Clone(bindings)
	for i, b := range next {
		idx := slices.IndexFunc(catalog, func(p claphost.ParameterInfo) bool { return p.ID == b.ParamID })
		if idx < 0 {
			return fmt.Errorf("unknown plugin parameter %d", b.ParamID)
		}
		if err := b.Validate(catalog[idx]); err != nil {
			return err
		}
		if s.bindingLocked(b.ParamID) >= 0 || slices.ContainsFunc(next[:i], func(old MacroBinding) bool { return old.ParamID == b.ParamID }) || slices.ContainsFunc(s.automation, func(l claphost.AutomationLane) bool { return l.ParamID == b.ParamID }) {
			return fmt.Errorf("parameter %d already has a macro or automation lane", b.ParamID)
		}
	}
	params, err := s.getParamsLocked()
	if err != nil {
		return err
	}
	for i, b := range next {
		j := slices.IndexFunc(params, func(p ParamValue) bool { return p.ID == b.ParamID })
		if j < 0 {
			return fmt.Errorf("unreadable plugin parameter %d", b.ParamID)
		}
		next[i].base = params[j].Value
	}
	s.macroBindings = append(s.macroBindings, next...)
	return nil
}

// ReleaseMacro replaces the binding with an optional printed lane. A worker
// refusal leaves the live binding intact.
func (s *Slot) ReleaseMacro(binding MacroBinding, print *claphost.AutomationLane) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.bindingLocked(binding.ParamID)
	if idx < 0 || s.macroBindings[idx] != binding {
		return fmt.Errorf("refresh the plugin binding")
	}
	if print == nil {
		if err := s.setParamLocked(binding.ParamID, binding.base); err != nil {
			return err
		}
	} else {
		if print.ParamID != binding.ParamID {
			return fmt.Errorf("different print destination")
		}
		if err := s.setAutomationLocked(*print); err != nil {
			return err
		}
		s.cachedParams[binding.ParamID] = binding.base
	}
	s.macroBindings = slices.Delete(s.macroBindings, idx, idx+1)
	return nil
}

// Called on the worker side with s.mu held. Only use spare event capacity.
// Prefix frame-zero controls without displacing or reordering note releases.
func (s *Slot) macroEvents(pos Transport, buf []Event) int {
	n := 0
	for _, b := range s.macroBindings {
		if n >= len(buf) {
			s.droppedEvents.Add(uint64(len(s.macroBindings) - n))
			break
		}
		v := b.base
		if pos.MacroNames != nil {
			for i, name := range pos.MacroNames {
				if name == b.Macro {
					v = b.Value(float64(pos.MacroValues[i]))
					break
				}
			}
		}
		buf[n] = Event{Kind: EventParam, ID: b.ParamID, Value: v}
		n++
	}
	return n
}
