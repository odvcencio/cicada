//go:build js && wasm

package main

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

const (
	meterLabelEvery = 500 * time.Millisecond
	meterLostAfter  = 3 // failed fetches in a row before the meters read no signal
)

// stripHold is one meter's pure state (meterState) plus the element and the
// values last written to it, so painting can skip unchanged writes.
type stripHold struct {
	meterState
	// The element and the values last written to it. A re-render brings a new
	// element, which starts with nothing written.
	element          js.Value
	css, clip, label string
}

// mountStripMeters updates the strip meters in the shell Mixer from
// /api/meters. It polls 20 times a second while the Mixer view and the
// document are visible, and checks for visibility four times a second
// otherwise. Each meter element ([data-meter]) gets --peak, --rms and --hold
// (0 to 1 over -60 to +6 dBFS) and data-clip. Its aria-label and the master
// loudness text change at most twice a second. "Reset peaks"
// ([data-mixer-reset-peaks]) drops every hold tick and clip lamp before the
// next frame, instead of after their one and three seconds.
func mountStripMeters() enginewasm.Handle {
	document := js.Global().Get("document")
	ctx, cancel := context.WithCancel(context.Background())
	holds := map[string]*stripHold{}
	var labelled time.Time
	var proCache stripMasterProCache
	var rollingGR rollingGRHold
	var eqState eqSpectrumState
	failures := 0
	var reset atomic.Bool
	onReset := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			if target := args[0].Get("target"); workspacePresent(target) && target.Get("closest").Type() == js.TypeFunction && workspacePresent(target.Call("closest", "[data-mixer-reset-peaks]")) {
				reset.Store(true)
			}
		}
		return nil
	})
	document.Call("addEventListener", "click", onReset)
	go func() {
		for {
			mixerVisible := stripMetersVisible(document)
			eqVisible := eqSpectrumVisible(document)
			visible := mixerVisible || eqVisible
			wait := 250 * time.Millisecond
			if visible {
				wait = time.Second / 20
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if !visible {
				continue
			}
			// Master starts silent, so a frame without it does not read 0 dBFS.
			silent := meterFrame{Master: masterMeter{pair: pair{Peak: meterSilent, RMS: meterSilent}}}
			frame := silent
			if readNativeJSON(ctx, "/api/meters", 2*time.Second, 64<<10, &frame) != nil {
				if ctx.Err() != nil {
					continue
				}
				failures++
				if failures == meterLostAfter {
					// Show silence instead of the last level, and drop the
					// holds and clip lamps. The next good frame paints again.
					resetStripHolds(holds)
					rollingGR.reset()
					if mixerVisible {
						paintStripMeters(document, silent, holds, &labelled, true)
						paintStripMasterPro(document, silent, &proCache, &rollingGR, time.Now())
					}
					if eqVisible {
						paintEQSpectrums(document, nil, &eqState)
					}
				}
				continue
			}
			if ctx.Err() != nil {
				continue
			}
			failures = 0
			// A reset forgets the holds; this frame starts them again at the
			// level it carries, so a channel that still clips stays lit.
			cleared := reset.Swap(false)
			if cleared {
				resetStripHolds(holds)
				rollingGR.reset()
			}
			if mixerVisible {
				paintStripMeters(document, frame, holds, &labelled, cleared)
				paintStripMasterPro(document, frame, &proCache, &rollingGR, time.Now())
			}
			if eqVisible {
				paintEQSpectrums(document, frame.Analysis.Spectrum, &eqState)
			}
		}
	}()
	var once sync.Once
	return enginewasm.HandleFunc(func() {
		once.Do(func() {
			cancel()
			document.Call("removeEventListener", "click", onReset)
			onReset.Release()
		})
	})
}

// stripMetersVisible reports whether the Mixer view is on screen in a visible
// document. A hidden tab panel or region has no client rects.
func stripMetersVisible(document js.Value) bool {
	if document.Get("hidden").Bool() {
		return false
	}
	panel := document.Call("getElementById", "view-panel-mixer")
	return !panel.IsNull() && panel.Call("getClientRects").Get("length").Int() > 0
}

// resetStripHolds drops every meter's hold tick and clip latch, so the next
// frame starts each one again at the level it carries.
func resetStripHolds(holds map[string]*stripHold) {
	for _, hold := range holds {
		hold.reset()
	}
}

func (f meterFrame) lookup(id string) pair {
	kind, name, _ := strings.Cut(id, ":")
	var source map[string]pair
	switch kind {
	case "master":
		return f.Master.pair
	case "track":
		source = f.Tracks
	case "bus":
		source = f.Buses
	case "return":
		source = f.Returns
	}
	if found, ok := source[name]; ok {
		return found
	}
	return pair{Peak: meterSilent, RMS: meterSilent}
}

func paintStripMeters(document js.Value, frame meterFrame, holds map[string]*stripHold, labelled *time.Time, force bool) {
	now := time.Now()
	announce := force || now.Sub(*labelled) >= meterLabelEvery
	if announce {
		*labelled = now
	}
	meters := document.Call("querySelectorAll", "[data-meter]")
	for i := range meters.Get("length").Int() {
		element := meters.Index(i)
		id := element.Call("getAttribute", "data-meter").String()
		level := frame.lookup(id)
		peak, rms := finiteDB(level.Peak), finiteDB(level.RMS)
		hold := holds[id]
		if hold == nil {
			hold = &stripHold{}
			holds[id] = hold
		}
		if !hold.element.Equal(element) {
			hold.element, hold.css, hold.clip, hold.label = element, "", "", ""
		}
		holdDB, clipped := hold.update(now, peak)
		if css := fmt.Sprintf("--peak:%.3f;--rms:%.3f;--hold:%.3f", meterFraction(peak), meterFraction(rms), meterFraction(holdDB)); css != hold.css {
			element.Get("style").Set("cssText", css)
			hold.css = css
		}
		if clip := fmt.Sprint(clipped); clip != hold.clip {
			element.Call("setAttribute", "data-clip", clip)
			hold.clip = clip
		}
		if announce {
			name := element.Call("getAttribute", "data-meter-name").String()
			label := fmt.Sprintf("%s meter, peak %.1f dBFS, RMS %.1f dBFS", name, peak, rms)
			if peak <= meterSilent {
				label = name + " meter, no signal"
			} else if clipped {
				label += ", clipping"
			}
			if label != hold.label {
				element.Call("setAttribute", "aria-label", label)
				hold.label = label
			}
		}
	}
	if !announce {
		return
	}
	loudness := frame.Loudness
	text := func(key string, value *float64) {
		shown := "—"
		if value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) {
			shown = fmt.Sprintf("%.1f", *value)
		}
		if target := document.Call("querySelector", `[data-loudness="`+key+`"]`); !target.IsNull() {
			target.Set("textContent", shown)
		}
	}
	text("momentary", loudness.Momentary)
	text("short_term", loudness.Short)
	text("integrated", loudness.Integrated)
	text("true_peak", loudness.TruePeak)
}
