//go:build tinygo && !band

package drum

import (
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
)

// The persistent marching battery is excluded from the tinygo core kernel:
// drumBandEnabled is the constant false, so every gated call in kit.go
// dead-code-eliminates, bandLane and kitBandDC are empty, and
// cicada-kernel.wasm gains zero bytes. These stubs keep the API compiling
// unchanged for core callers.
const drumBandEnabled = false

// bandLane is empty in the core build: a battery binding costs nothing.
type bandLane struct{}

// kitBandDC is empty in the core build: no DC blocker state, no frame
// counter.
type kitBandDC struct{}

func (v *laneVoice) clearBand() {}

func (v *laneVoice) bandActive() bool { return false }

func (v *laneVoice) bandReset() {}

func (v *laneVoice) bandNext(k *Kit) float64 { return 0 }

func (k *Kit) bandInitDC() {}

func (k *Kit) bandResetDC() {}

func (k *Kit) bandFinish(l, r, bandL, bandR float64) (float64, float64) { return l, r }

func (k *Kit) bandHitLane(lane Lane, velocity uint8, accent bool) bool { return false }

func (k *Kit) bandNoteOffLane(lane Lane, contact bool) bool { return false }

// BindBattery refuses in the core build: the marching battery is not part
// of cicada-kernel.wasm.
func (k *Kit) BindBattery(lane Lane, role modeledkit.BandDrumRole, levelDB, pan float64, rollEnabled bool) error {
	return validationError("marching battery is not available in this build")
}

// TriggerStroke is a no-op in the core build.
func (k *Kit) TriggerStroke(lane Lane, velocity uint8, stroke seq.StrokeKind, pressure float32) {}

// HitStroke is a no-op in the core build.
func (k *Kit) HitStroke(lane Lane, velocity uint8, stroke seq.StrokeKind, pressure float32) {}
