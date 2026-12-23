//go:build !tinygo

package clap

import (
	"fmt"
	"slices"

	"m31labs.dev/cicada/host/claphost"
)

// Automation returns a snapshot for the rack, preset writer or freeze.
func (s *Slot) Automation() []claphost.AutomationLane {
	s.mu.Lock()
	defer s.mu.Unlock()
	lanes := slices.Clone(s.automation)
	for i := range lanes {
		lanes[i].Points = slices.Clone(lanes[i].Points)
	}
	return lanes
}

func (s *Slot) sendAutomationLocked(lanes []claphost.AutomationLane) error {
	data, err := claphost.EncodeAutomation(lanes)
	if err != nil {
		return err
	}
	_, err = s.rpcLocked(opAutomation, data)
	return err
}

// SetAutomation changes just one lane. Keep the manual value, even when
// the worker reports a moving parameter or restores a saved state.
func (s *Slot) SetAutomation(lane claphost.AutomationLane) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bindingLocked(lane.ParamID) >= 0 {
		return fmt.Errorf("parameter %d follows a macro. Print or unbind it first", lane.ParamID)
	}
	return s.setAutomationLocked(lane)
}

func (s *Slot) setAutomationLocked(lane claphost.AutomationLane) error {
	if len(lane.Points) == 0 {
		return fmt.Errorf("supply at least one automation point")
	}
	next := slices.Clone(s.automation)
	lane.Points = slices.Clone(lane.Points)
	idx := slices.IndexFunc(next, func(l claphost.AutomationLane) bool { return l.ParamID == lane.ParamID })
	if idx >= 0 {
		next[idx] = lane
	} else {
		next = append(next, lane)
	}
	base, found := s.cachedParams[lane.ParamID]
	if !found {
		current, err := s.getParamsLocked()
		if err != nil {
			return err
		}
		for _, p := range current {
			if p.ID == lane.ParamID {
				base, found = p.Value, true
				break
			}
		}
		if !found {
			return fmt.Errorf("unknown parameter %d", lane.ParamID)
		}
	}
	if err := s.sendAutomationLocked(next); err != nil {
		return err
	}
	s.cachedParams[lane.ParamID] = base
	s.automation = next
	return nil
}

// ClearAutomation restores the manual value on the next processed block.
// Queue it while the old lane still owns the parameter, so a rejected
// replacement leaves the old curve in control.
func (s *Slot) ClearAutomation(id uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := slices.IndexFunc(s.automation, func(l claphost.AutomationLane) bool { return l.ParamID == id })
	if idx < 0 {
		return fmt.Errorf("parameter %d has no automation", id)
	}
	next := slices.Delete(slices.Clone(s.automation), idx, idx+1)
	if err := s.setParamLocked(id, s.cachedParams[id]); err != nil {
		return err
	}
	if err := s.sendAutomationLocked(next); err != nil {
		return err
	}
	s.automation = next
	return nil
}
