//go:build js && wasm

package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

func mountGraphPackBuilder(host enginewasm.Context) (enginewasm.Handle, error) {
	panel := resolveMountTarget(host, "[data-graph-pack-builder]")
	if !workspacePresent(panel) {
		return enginewasm.HandleFunc(func() {}), nil
	}
	form := elClosest(panel, "form")
	status := panel.Call("querySelector", "[data-graph-pack-estimate]")
	render := panel.Call("querySelector", "[value=pack]")
	if !workspacePresent(form) || !workspacePresent(status) || !workspacePresent(render) {
		return enginewasm.HandleFunc(func() {}), nil
	}
	names := [5]string{"key_low", "key_high", "key_step", "hold_ms", "release_ms"}
	maxRec, _ := strconv.Atoi(workspaceAttr(panel, "data-max-recordings"))
	maxPCM, _ := strconv.ParseInt(workspaceAttr(panel, "data-max-pcm"), 10, 64)

	estimate := func() {
		elems := form.Get("elements")
		var vals [5]int
		valid := true
		for i, name := range names {
			inp := elems.Get(name)
			if !workspacePresent(inp) || !inp.Get("validity").Get("valid").Bool() {
				valid = false
				break
			}
			v, ok := valueAsInt(inp)
			if !ok {
				valid = false
				break
			}
			vals[i] = v
		}
		low, high, step, hold, release := vals[0], vals[1], vals[2], vals[3], vals[4]
		if valid && (low > high || step < 1) {
			valid = false
		}
		velParts := strings.Split(workspaceString(elems.Get("velocities"), "value"), ",")
		if len(velParts) == 0 || len(velParts) > 8 {
			valid = false
		}
		prevVel := 0
		if valid {
			for _, part := range velParts {
				v, err := strconv.Atoi(strings.TrimSpace(part))
				if err != nil || v <= prevVel || v > 127 {
					valid = false
					break
				}
				prevVel = v
			}
		}
		var count int
		var bytes int64
		var exceeds bool
		if valid {
			count = (int(math.Ceil(float64(high-low)/float64(step))) + 1) * len(velParts)
			bytes = int64(count) * int64(hold+release) * 48 * 8
			exceeds = count > maxRec || bytes > maxPCM
		}
		render.Set("disabled", !valid || exceeds)
		status.Call("toggleAttribute", "data-error", !valid || exceeds)
		if !valid {
			status.Set("textContent", "Use an ordered MIDI range and up to eight increasing velocities.")
			return
		}
		size := fmt.Sprintf("%.1f", float64(bytes)/(1024*1024))
		if exceeds {
			status.Set("textContent", fmt.Sprintf("%d recordings · %s MiB decoded. Use fewer roots or velocities, or shorten the render.", count, size))
			return
		}
		status.Set("textContent", fmt.Sprintf("%d recordings · %.2f s each · %s MiB decoded", count, float64(hold+release)/1000.0, size))
	}

	var eb eventBinder
	eb.on(panel, "input", func(js.Value) { estimate() })
	eb.on(form, "submit", func(ev js.Value) {
		if sub := ev.Get("submitter"); workspacePresent(sub) && workspaceString(sub, "value") == "pack" {
			status.Set("textContent", "Rendering keys and velocity layers…")
		}
	})
	estimate()
	return enginewasm.HandleFunc(eb.releaseAll), nil
}
