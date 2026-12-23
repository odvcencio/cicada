//go:build !tinygo

package clap

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"m31labs.dev/cicada/host/claphost"
)

// Each track has a single pipeline. Its worker goroutine runs the instrument
// or first effect followed by synchronous effect workers. Extra inserts never
// add a pipeline block or run a worker RPC on the audio callback.
type Insert struct {
	ID              uint64
	Name            string
	Vendor, Version string
	Slot            *Slot
	Parameters      []claphost.ParameterInfo
	Bypass          bool
}

type insertChain struct{ effects []Insert }

var nextInsertID atomic.Uint64

// Inserts returns a control-side copy. IDs stay with their instance on moves.
func (s *Slot) Inserts() []Insert {
	if chain := s.chain.Load(); chain != nil {
		return slices.Clone(chain.effects)
	}
	return nil
}

func (s *Slot) insertLatency() uint32 {
	var frames uint32
	if chain := s.chain.Load(); chain != nil {
		for _, fx := range chain.effects {
			if !fx.Bypass {
				frames += fx.Slot.pluginLatency.Load()
			}
		}
	}
	return frames
}

// The worker serializes the entire input before updating either output. A
// failed insert leaves the previous signal in place for downstream effects.
func (s *Slot) renderInserts(pos Transport, left, right []float32) {
	if chain := s.chain.Load(); chain != nil {
		for _, fx := range chain.effects {
			if !fx.Bypass && fx.Slot.State() == StateReady {
				_ = fx.Slot.RenderAt(pos, nil, left, right, left, right)
			}
		}
	}
}

func (s *Slot) publishInserts(effects []Insert) {
	s.chain.Store(&insertChain{effects: effects})
	s.AdvancePipelineGeneration()
}

// AddInsert starts and validates a new worker before publishing the new order.
// The parent takes sole responsibility for the worker's lifetime.
func (s *Slot) AddInsert(ctx context.Context, path string, desc claphost.PluginDescriptor, values []ParamValue) (uint64, error) {
	return s.AddPinnedInsert(ctx, path, desc, values, "")
}

// AddPinnedInsert verifies the catalog binary before publishing the effect.
func (s *Slot) AddPinnedInsert(ctx context.Context, path string, desc claphost.PluginDescriptor, values []ParamValue, pin string) (uint64, error) {
	if s.isInsert {
		return 0, fmt.Errorf("add effects to the track, not to an insert")
	}
	if len(s.Inserts()) >= claphost.MaxInserts {
		return 0, fmt.Errorf("the track already has %d inserts", claphost.MaxInserts)
	}
	device, err := OpenSlot(ctx, SlotConfig{ExpectedSHA256: pin, WorkerPath: s.worker, PluginPath: path, PluginID: desc.ID,
		SampleRate: s.cfg.SampleRate, MaxFrames: s.cfg.MaxFrames, Offline: s.cfg.Offline})
	if err != nil {
		return 0, err
	}
	device.isInsert = true
	if !device.Info().HasAudioIn {
		_ = device.Close()
		return 0, fmt.Errorf("%s does not accept audio input", desc.Name)
	}
	for _, p := range values {
		if err := device.SetParam(p.ID, p.Value); err != nil {
			_ = device.Close()
			return 0, err
		}
	}
	s.insertMu.Lock()
	defer s.insertMu.Unlock()
	effects := s.Inserts()
	if s.insertsClosed || len(effects) >= claphost.MaxInserts {
		_ = device.Close()
		return 0, fmt.Errorf("the track was closed or has no free insert slots")
	}
	id := nextInsertID.Add(1)
	s.publishInserts(append(effects, Insert{ID: id, Name: desc.Name, Vendor: desc.Vendor, Version: desc.Version, Parameters: desc.Parameters, Slot: device}))
	return id, nil
}

func (s *Slot) editInserts(id uint64, edit func([]Insert, int) ([]Insert, error)) error {
	s.insertMu.Lock()
	defer s.insertMu.Unlock()
	effects := s.Inserts()
	for i, fx := range effects {
		if fx.ID != id {
			continue
		}
		next, err := edit(effects, i)
		if err != nil {
			return err
		}
		s.publishInserts(next)
		if len(next) < len(effects) {
			closeInsert(fx.Slot)
		}
		return nil
	}
	return fmt.Errorf("insert %d is no longer on this track", id)
}

// MoveInsert moves one position earlier (-1) or later (+1).
func (s *Slot) MoveInsert(id uint64, step int) error {
	return s.editInserts(id, func(effects []Insert, i int) ([]Insert, error) {
		if (step != 1 && step != -1) || i+step < 0 || i+step >= len(effects) {
			return nil, fmt.Errorf("cannot move insert %d outside its chain", id)
		}
		effects[i], effects[i+step] = effects[i+step], effects[i]
		return effects, nil
	})
}

func (s *Slot) BypassInsert(id uint64, bypass bool) error {
	return s.editInserts(id, func(effects []Insert, i int) ([]Insert, error) {
		effects[i].Bypass = bypass
		return effects, nil
	})
}

func (s *Slot) RemoveInsert(id uint64) error {
	return s.editInserts(id, func(effects []Insert, i int) ([]Insert, error) {
		return slices.Delete(effects, i, i+1), nil
	})
}

func closeInsert(device *Slot) {
	// A synchronous insert may hold its mutex while waiting on a hung
	// processor. Unblock that read before joining the parent pipeline.
	// Even a currently idle insert can start one last read on a block
	// holding the previous chain snapshot.
	stop := time.AfterFunc(300*time.Millisecond, device.closeWorkerPipesAndKill)
	_ = device.Close()
	stop.Stop()
}

func (s *Slot) closeInserts() {
	s.insertMu.Lock()
	defer s.insertMu.Unlock()
	s.insertsClosed = true
	if old := s.chain.Swap(nil); old != nil {
		for _, fx := range old.effects {
			closeInsert(fx.Slot)
		}
	}
}

// Overrides includes edits queued while transport was stopped. A component
// state snapshot alone can lag behind the next block's parameter queue.
func (s *Slot) Overrides() []claphost.ParamOverride {
	return s.manualValues(false)
}

// SessionOverrides keeps the manual value under macro control. An opaque
// state dump can contain the last gesture instead of that value.
func (s *Slot) SessionOverrides() []claphost.ParamOverride {
	return s.manualValues(true)
}

func (s *Slot) manualValues(includeBound bool) []claphost.ParamOverride {
	s.mu.Lock()
	defer s.mu.Unlock()
	values := s.cachedParams
	if includeBound && len(s.macroBindings) > 0 {
		values = make(map[uint32]float64, len(s.cachedParams)+len(s.macroBindings))
		for id, value := range s.cachedParams {
			values[id] = value
		}
		for _, b := range s.macroBindings {
			values[b.ParamID] = b.base
		}
	}
	ids := make([]uint32, 0, len(values))
	for id := range values {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var params []claphost.ParamOverride
	for _, id := range ids {
		params = append(params, claphost.ParamOverride{ID: strconv.FormatUint(uint64(id), 10), Value: values[id]})
	}
	return params
}
