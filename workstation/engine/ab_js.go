//go:build js && wasm

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"syscall/js"
	"time"

	"m31labs.dev/cicada/internal/monitor"
	enginewasm "m31labs.dev/gosx/engine/wasm"
)

type abPlayer struct {
	noteSource, noteGain                                    js.Value
	noteCache                                               map[int]js.Value
	cancelNote                                              context.CancelFunc
	looping                                                 bool
	ctx                                                     context.Context
	cancelLoad                                              context.CancelFunc
	root, form, status, load, player, play, position, clock js.Value
	audio, constructor, output                              js.Value
	buffers, sources, gains                                 [2]js.Value
	matrix                                                  [4]js.Value
	loop, match, listen                                     js.Value
	tick                                                    js.Func
	timer                                                   js.Value
	events                                                  eventBinder
	pair                                                    monitor.Pair
	duration, offset, startTime                             float64
	selected                                                string
	playing                                                 bool
}

func mountAB(host enginewasm.Context) (enginewasm.Handle, error) {
	panel := host.Mount().Call("querySelector", ".ab-monitor")
	if !workspacePresent(panel) {
		return nil, fmt.Errorf("missing comparison controls")
	}
	ctx, cancel := context.WithCancel(context.Background())
	u := &abPlayer{ctx: ctx, root: panel, selected: "a"}
	get := func(selector string) js.Value { return panel.Call("querySelector", selector) }
	u.constructor = js.Global().Get("AudioContext")
	if u.constructor.Type() != js.TypeFunction {
		u.constructor = js.Global().Get("webkitAudioContext")
	}
	u.status = get("[role=status]")
	u.root.Set("hidden", false)
	u.load = u.control("load")
	if u.constructor.Type() != js.TypeFunction {
		u.load.Set("disabled", true)
		u.status.Set("textContent", "This browser has no Web Audio support for paired listening.")
		return enginewasm.HandleFunc(cancel), nil
	}
	u.player, u.clock, u.position = get(".ab-player"), get("output"), u.control("position")
	u.play, u.loop, u.match, u.listen = u.control("play"), u.control("loop"), u.control("match"), get("[name=listen]")
	u.tick = js.FuncOf(func(js.Value, []js.Value) any { u.updateClock(); return nil })
	u.events.on(u.load, "click", func(js.Value) { u.prepare() })
	for _, name := range []string{"a", "b", "diff"} {
		u.events.on(u.control(name), "click", func(js.Value) {
			u.selected = name
			u.mix()
		})
	}
	u.events.on(u.play, "click", func(js.Value) {
		if u.playing {
			u.stop(false)
			return
		}
		u.start()
	})
	u.events.on(u.control("reset"), "click", func(js.Value) { u.seek(0) })
	u.events.on(u.position, "input", func(js.Value) { u.seek(u.position.Get("valueAsNumber").Float()) })
	u.events.on(u.listen, "change", func(js.Value) { u.mix() })
	u.events.on(u.match, "change", func(js.Value) { u.mix() })
	u.events.on(u.loop, "change", func(js.Value) {
		if u.playing {
			u.offset = u.elapsed()
			u.startTime = u.audio.Get("currentTime").Float()
			u.looping = u.loop.Get("checked").Bool()
			for _, source := range u.sources {
				source.Set("loop", u.looping)
			}
		}
	})
	for _, name := range []string{"bar", "bars"} {
		u.events.on(get("[name="+name+"]"), "input", func(js.Value) { u.invalidate("Passage changed. Prepare a new comparison.") })
	}
	tool := panel.Call("closest", ".score-tool")
	u.form = tool.Call("querySelector", ".desk-controls")
	if workspacePresent(u.form) {
		if workspacePresent(u.form.Call("querySelector", ".desk-rack")) {
			u.bindRack()
		}
		u.bindDesign()
		u.events.on(u.form, "input", func(e js.Value) {
			if !workspacePresent(elClosest(e.Get("target"), ".desk-targets, .desk-remix, [name=add_kind]")) {
				u.soundChanged()
			}
		})
	}
	// Native preview transport and the paired monitor are mutually exclusive.
	audio := tool.Call("querySelectorAll", "audio")
	for i := 0; i < audio.Length(); i++ {
		u.events.on(audio.Index(i), "play", func(js.Value) { u.stopNote(); u.stop(false) })
	}
	u.events.on(js.Global(), "pagehide", func(js.Value) { u.stopNote(); u.stop(false) })
	panel.Call("setAttribute", "data-ab-ready", "true")
	return enginewasm.HandleFunc(func() {
		cancel()
		u.stopNote()
		u.stop(true)
		u.events.releaseAll()
		u.tick.Release()
		if workspacePresent(u.audio) {
			u.audio.Call("close")
		}
	}), nil
}

func (u *abPlayer) control(name string) js.Value {
	return u.root.Call("querySelector", "[data-ab="+name+"]")
}

func (u *abPlayer) invalidate(msg string) {
	if u.cancelLoad != nil {
		u.cancelLoad()
		u.cancelLoad = nil
	}
	u.stop(true)
	u.buffers = [2]js.Value{}
	u.duration = 0
	u.player.Set("hidden", true)
	u.status.Set("textContent", msg)
	u.load.Set("disabled", false)
}

func (u *abPlayer) prepare() {
	u.stopNote()
	mode := workspaceAttr(u.root, "data-mode")
	form := js.Global().Get("FormData").New()
	if mode == "patch" {
		if !workspacePresent(u.form) || !u.form.Call("reportValidity").Bool() {
			return
		}
		form = js.Global().Get("FormData").New(u.form)
		form.Call("delete", "donor")
	} else {
		for _, k := range []string{"review", "bar", "bars", "csrf_token"} {
			input := u.root.Call("querySelector", "[name="+k+"]")
			if !input.Call("reportValidity").Bool() {
				return
			}
			form.Call("set", k, input.Get("value"))
		}
	}
	form.Call("set", "mode", mode)
	u.invalidate("Rendering both versions…")
	u.load.Set("disabled", true)
	if !workspacePresent(u.audio) {
		u.audio = u.constructor.New(map[string]any{"latencyHint": "playback"})
	}
	ctx, cancel := context.WithCancel(u.ctx)
	u.cancelLoad = cancel
	go func() {
		pair, buffers, err := u.decode(ctx, form)
		if ctx.Err() != nil {
			return
		}
		cancel()
		u.cancelLoad = nil
		u.load.Set("disabled", false)
		if err != nil {
			u.status.Set("textContent", err.Error())
			return
		}
		u.pair, u.buffers = pair, buffers
		u.duration = buffers[0].Get("duration").Float()
		u.selected = "a"
		u.position.Set("max", u.duration)
		u.match.Set("disabled", pair.MatchedLUFS == nil)
		u.match.Set("checked", pair.MatchedLUFS != nil)
		u.player.Set("hidden", false)
		u.load.Set("textContent", "Refresh A/B")
		u.mix()
		u.updateClock()
		u.waveforms()
	}()
}

func (u *abPlayer) decode(ctx context.Context, form js.Value) (pair monitor.Pair, buffers [2]js.Value, err error) {
	bounded, cancel := context.WithTimeout(ctx, 125*time.Second)
	defer cancel()
	resp, call, err := fetchJS(bounded, workspaceAttr(u.root, "data-url"), "POST", nil, form)
	if err != nil {
		return pair, buffers, fmt.Errorf("comparison could not reach Studio")
	}
	if err := checkResponseOKJS(bounded, resp); err != nil {
		return pair, buffers, err
	}
	meta := resp.Get("headers").Call("get", monitor.Header)
	if meta.Type() != js.TypeString || json.Unmarshal([]byte(meta.String()), &pair) != nil || !pair.Valid() {
		call.abort()
		return pair, buffers, fmt.Errorf("incomplete comparison metadata")
	}
	payload, err := call.await(resp.Call("arrayBuffer"))
	if err != nil || payload.Get("byteLength").Int() != pair.ABytes+pair.BBytes {
		return pair, buffers, fmt.Errorf("incomplete comparison audio")
	}
	for i, clip := range []js.Value{payload.Call("slice", 0, pair.ABytes), payload.Call("slice", pair.ABytes)} {
		if err := bounded.Err(); err != nil {
			return pair, buffers, err
		}
		buf, err := awaitPromiseJS(bounded, u.audio.Call("decodeAudioData", clip))
		if err != nil || buf.Get("numberOfChannels").Int() != 2 || buf.Get("length").Int() == 0 {
			return pair, buffers, fmt.Errorf("this browser could not decode the stereo previews")
		}
		buffers[i] = buf
	}
	if buffers[0].Get("length").Int() != buffers[1].Get("length").Int() {
		return pair, buffers, fmt.Errorf("unequal comparison lengths")
	}
	return pair, buffers, nil
}

func (u *abPlayer) start() {
	if u.duration <= 0 || u.playing {
		return
	}
	u.stopNote()
	native := u.root.Call("closest", ".score-tool").Call("querySelectorAll", "audio")
	for i := 0; i < native.Length(); i++ {
		native.Index(i).Call("pause")
	}
	ac := u.audio
	ac.Call("resume")
	split, merge := ac.Call("createChannelSplitter", 2), ac.Call("createChannelMerger", 2)
	u.output = ac.Call("createGain")
	merge.Call("connect", u.output)
	u.output.Call("connect", ac.Get("destination"))
	for i, coefficient := range abMatrix(u.listen.Get("value").String()) {
		node := ac.Call("createGain")
		node.Get("gain").Set("value", coefficient)
		split.Call("connect", node, i%2, 0)
		node.Call("connect", merge, 0, i/2)
		u.matrix[i] = node
	}
	u.looping = u.loop.Get("checked").Bool()
	for i, coefficient := range abGains(u.pair, u.selected, u.match.Get("checked").Bool()) {
		source, gain := ac.Call("createBufferSource"), ac.Call("createGain")
		source.Set("buffer", u.buffers[i])
		source.Set("loop", u.looping)
		gain.Get("gain").Set("value", coefficient)
		source.Call("connect", gain)
		gain.Call("connect", split)
		u.sources[i], u.gains[i] = source, gain
	}
	if u.offset >= u.duration {
		u.offset = 0
	}
	u.startTime = ac.Get("currentTime").Float() + .018
	g := u.output.Get("gain")
	g.Call("setValueAtTime", 0, u.startTime)
	g.Call("linearRampToValueAtTime", 1, u.startTime+.006)
	for _, src := range u.sources {
		src.Call("start", u.startTime, u.offset)
	}
	u.playing = true
	u.play.Set("textContent", "Pause")
	u.timer = js.Global().Call("setInterval", u.tick, 45)
}

func (u *abPlayer) elapsed() float64 {
	if !u.playing {
		return u.offset
	}
	position := u.offset + max(0, u.audio.Get("currentTime").Float()-u.startTime)
	if u.looping {
		return math.Mod(position, u.duration)
	}
	return min(position, u.duration)
}

func (u *abPlayer) stop(reset bool) {
	if u.playing {
		js.Global().Call("clearInterval", u.timer)
		u.offset = u.elapsed()
		u.playing = false
		now := u.audio.Get("currentTime").Float()
		g := u.output.Get("gain")
		g.Call("cancelScheduledValues", now)
		g.Call("setTargetAtTime", 0, now, .002)
		for _, src := range u.sources {
			src.Call("stop", now+.014)
		}
		u.sources, u.gains, u.matrix = [2]js.Value{}, [2]js.Value{}, [4]js.Value{}
		u.output = js.Undefined()
		u.play.Set("textContent", "Play")
	}
	if reset {
		u.offset = 0
	}
}

func (u *abPlayer) seek(seconds float64) {
	playing := u.playing
	u.stop(true)
	u.offset = clampFloat(seconds, 0, u.duration)
	if playing {
		u.start()
	}
	u.updateClock()
}

func (u *abPlayer) updateClock() {
	pos := u.elapsed()
	if u.playing && pos >= u.duration {
		u.stop(true)
		pos = 0
	}
	u.position.Set("value", pos)
	u.clock.Set("textContent", fmt.Sprintf("%.2f / %.2f s", pos, u.duration))
	u.position.Call("setAttribute", "aria-valuetext", fmt.Sprintf("%.2f seconds", pos))
}

func (u *abPlayer) mix() {
	for i, id := range []string{"a", "b", "diff"} {
		button := u.control(id)
		button.Call("setAttribute", "aria-pressed", strconv.FormatBool(u.selected == id))
		if i < 2 {
			label := "Below gate"
			if level := []*float64{u.pair.ALUFS, u.pair.BLUFS}[i]; level != nil {
				label = fmt.Sprintf("%.1f LUFS", *level)
			}
			button.Call("querySelector", "small").Set("textContent", label)
		}
	}
	match := u.match.Get("checked").Bool()
	msg := "Original level difference. Peak protection stays on."
	switch {
	case u.pair.Identical:
		msg = "Both renders are identical. Choose a passage where the track plays."
	case u.pair.MatchedLUFS == nil:
		msg = "One side is below the loudness gate. Level matching is unavailable."
	case match:
		msg = fmt.Sprintf("Matched at %.1f LUFS  ·  A %+.1f dB  ·  B %+.1f dB", *u.pair.MatchedLUFS, u.pair.TrimA, u.pair.TrimB)
	}
	if u.selected == "diff" {
		msg += "  ·  Difference plays (A − B) ÷ 2."
	}
	u.status.Set("textContent", msg)
	if !u.playing {
		return
	}
	now := u.audio.Get("currentTime").Float()
	for i, v := range abGains(u.pair, u.selected, match) {
		u.gains[i].Get("gain").Call("setTargetAtTime", v, now, .004)
	}
	for i, v := range abMatrix(u.listen.Get("value").String()) {
		u.matrix[i].Get("gain").Call("setTargetAtTime", v, now, .004)
	}
}

// Draw stereo peak envelopes without doing per-sample calls across WASM.
func (u *abPlayer) waveforms() {
	canvas := u.root.Call("querySelector", "canvas")
	ctx := canvas.Call("getContext", "2d")
	if !workspacePresent(ctx) {
		return
	}
	w, h := canvas.Get("width").Int(), canvas.Get("height").Int()
	ctx.Call("clearRect", 0, 0, w, h)
	n := u.buffers[0].Get("length").Int()
	data := make([]byte, n*4)
	for index, buf := range u.buffers {
		peaks := make([]float64, w/4)
		for ch := 0; ch < 2; ch++ {
			f32 := buf.Call("getChannelData", ch)
			js.CopyBytesToGo(data, js.Global().Get("Uint8Array").New(f32.Get("buffer"), f32.Get("byteOffset"), len(data)))
			for i := 0; i < n; i++ {
				bin := int(int64(i) * int64(len(peaks)) / int64(n))
				peaks[bin] = max(peaks[bin], math.Abs(float64(math.Float32frombits(binary.LittleEndian.Uint32(data[4*i:])))))
			}
		}
		ctx.Set("fillStyle", []string{"#75d8bf", "#ffbf74"}[index])
		center := float64(h*(2*index+1)) / 4
		for i, p := range peaks {
			amp := max(1.0, math.Sqrt(min(1.0, p))*float64(h-6)/4)
			ctx.Call("fillRect", i*4, center-amp, 3, 2*amp)
		}
	}
}

func (u *abPlayer) soundChanged() {
	u.stopNote()
	u.noteCache = nil
	if status := u.form.Call("querySelector", ".desk-keys [role=status]"); workspacePresent(status) {
		status.Set("textContent", "Play a note to hear your changes.")
	}
	if code := u.form.Call("querySelector", ".desk-code"); workspacePresent(code) {
		code.Set("hidden", true)
	}
	u.invalidate("Settings changed. Prepare A/B to compare them or update the preview above.")
	u.form.Call("setAttribute", "data-edited", "true")
	u.form.Call("querySelector", "footer span").Set("textContent", "Save uses your edits. Update sound refreshes the preview.")
}

// The server owns the insert list and validates each posted patch. Keep the
// visible slots in sync with the preset so users can start from any chain.
func (u *abPlayer) bindRack() {
	rack := u.form.Call("querySelector", ".desk-rack")
	chain := u.form.Call("querySelector", "[name=chain]")
	slots := rack.Call("querySelectorAll", "select")
	check := func() {
		used := map[string]bool{}
		for i := 0; i < slots.Length(); i++ {
			slot := slots.Index(i)
			id := slot.Get("value").String()
			msg := ""
			if id != "off" && chain.Get("value").String() == "custom" {
				if used[id] {
					msg = "Each effect can appear once. Select a different effect or choose off."
				}
				used[id] = true
			}
			slot.Call("setCustomValidity", msg)
		}
		if len(used) == 0 && chain.Get("value").String() == "custom" {
			slots.Index(0).Call("setCustomValidity", "Choose at least one insert or use the dry chain.")
		}
	}
	u.events.on(chain, "input", func(js.Value) {
		if chain.Get("value").String() == "custom" {
			rack.Set("open", true)
		} else {
			option := chain.Get("selectedOptions").Index(0)
			order := strings.Split(workspaceAttr(option, "data-order"), ",")
			for i := 0; i < slots.Length(); i++ {
				val := "off"
				if i < len(order) && order[i] != "" {
					val = order[i]
				}
				slots.Index(i).Set("value", val)
			}
		}
		check()
	})
	u.events.on(rack, "input", func(js.Value) { chain.Set("value", "custom"); check() })
	buttons := rack.Call("querySelectorAll", "[data-move]")
	for i := 0; i < buttons.Length(); i++ {
		button := buttons.Index(i)
		button.Set("hidden", false)
		u.events.on(button, "click", func(js.Value) {
			from, _ := strconv.Atoi(workspaceAttr(button.Call("closest", "li"), "data-index"))
			step, _ := strconv.Atoi(workspaceAttr(button, "data-move"))
			to := from + step
			if to < 0 || to >= slots.Length() {
				return
			}
			a, b := slots.Index(from), slots.Index(to)
			prev := a.Get("value")
			a.Set("value", b.Get("value"))
			b.Set("value", prev)
			chain.Set("value", "custom")
			b.Call("focus")
			check()
			u.soundChanged()
		})
	}
}
