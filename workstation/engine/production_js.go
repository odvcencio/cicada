//go:build js && wasm

package main

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"syscall/js"
	"time"
)

func (u *abPlayer) bindDesign() {
	u.form.Call("setAttribute", "data-enhanced", "true")
	u.events.on(u.form, "input", func(e js.Value) {
		input := e.Get("target")
		if dial := elClosest(input, ".desk-dial"); workspacePresent(dial) {
			other := "range"
			if input.Get("type").String() == "range" {
				other = "number"
			}
			dial.Call("querySelector", "input[type="+other+"]").Set("value", input.Get("value"))
		}
	})
	if synth := u.form.Call("querySelector", ".desk-synth"); workspacePresent(synth) {
		u.drawSynth(synth)
		u.events.on(u.form, "input", func(js.Value) { u.drawSynth(synth) })
	}
	if effects := u.form.Call("querySelector", ".desk-effects"); workspacePresent(effects) {
		u.bindEffects(effects)
	}
	if code := u.form.Call("querySelector", ".desk-code"); workspacePresent(code) {
		btn := code.Call("querySelector", "button")
		btn.Set("hidden", false)
		u.events.on(btn, "click", func(js.Value) {
			text := code.Call("querySelector", "textarea")
			status := code.Call("querySelector", "p")
			text.Call("select")
			status.Set("textContent", "Code selected. Use your device’s Copy command.")
			clip := js.Global().Get("navigator").Get("clipboard")
			if workspacePresent(clip) && clip.Get("writeText").Type() == js.TypeFunction {
				copied := clip.Call("writeText", text.Get("value"))
				go func() {
					if _, err := awaitPromiseJS(u.ctx, copied); err == nil {
						status.Set("textContent", "Copied. Paste the code into Open a saved patch.")
					}
				}()
			}
		})
	}
	u.bindKeys()
}

func (u *abPlayer) drawSynth(synth js.Value) {
	cards := synth.Call("querySelectorAll", ".desk-osc")
	audible := false
	for i := 0; i < cards.Length(); i++ {
		card := cards.Index(i)
		wave := card.Call("querySelector", "select").Get("value").String()
		level := card.Call("querySelector", "input[name$=_level]").Get("valueAsNumber").Float()
		if wave != "off" && level > 0 {
			audible = true
		}
		canvas := card.Call("querySelector", "canvas")
		ctx := canvas.Call("getContext", "2d")
		if !workspacePresent(ctx) {
			continue
		}
		ctx.Call("clearRect", 0, 0, 208, 60)
		ctx.Set("strokeStyle", js.Global().Call("getComputedStyle", canvas).Get("color"))
		ctx.Set("lineWidth", 3)
		ctx.Call("beginPath")
		if math.IsNaN(level) {
			level = 0
		}
		for x := 0; x <= 208; x += 2 {
			phase := math.Mod(float64(x)/104, 1)
			v := 0.0
			switch wave {
			case "sine":
				v = math.Sin(2 * math.Pi * phase)
			case "square", "pulse":
				v = -1
				if phase < 0.28 || (wave == "square" && phase < 0.5) {
					v = 1
				}
			case "saw":
				v = 2*phase - 1
			case "noise":
				v = math.Sin(float64(x)*53.2) * math.Cos(float64(x)*15.8)
			}
			ctx.Call("lineTo", x, 30-25*v*min(1, max(0, level)))
		}
		ctx.Call("stroke")
	}
	msg := ""
	if !audible {
		msg = "Choose at least one waveform with its level above zero."
	}
	cards.Index(0).Call("querySelector", "select").Call("setCustomValidity", msg)
	read := func(name string) float64 {
		value := u.form.Call("querySelector", "[name="+name+"]").Get("valueAsNumber").Float()
		if math.IsNaN(value) {
			return 0
		}
		return max(0, value)
	}
	attack, decay, release := read("attack"), read("synth_decay"), read("release")
	scale := 176 / (attack + decay + release + 120)
	x := 4 + attack*scale
	y := 34 - min(1, read("synth_sustain"))*31
	points := fmt.Sprintf("0,34 %.1f,3 %.1f,%.1f %.1f,%.1f 249,34", x, x+decay*scale, y, 245-release*scale, y)
	synth.Call("querySelector", "polyline").Call("setAttribute", "points", points)
}

func (u *abPlayer) bindEffects(rack js.Value) {
	list := rack.Call("querySelector", "ol")
	limit, _ := strconv.Atoi(workspaceAttr(rack, "data-max"))
	add := rack.Call("querySelector", "button[value=fx-add]")
	refresh := func() {
		cards := list.Get("children")
		n := cards.Length()
		add.Set("disabled", n >= limit)
		rack.Call("querySelector", "[name=fx_count]").Set("value", strconv.Itoa(n))
		rack.Call("querySelector", "[role=status]").Set("textContent", fmt.Sprintf("%d / %d slots", n, limit))
		for i := 0; i < n; i++ {
			row := cards.Index(i)
			row.Call("querySelector", "small").Set("textContent", fmt.Sprintf("%02d", i+1))
			inputs := row.Call("querySelectorAll", "input")
			for j := 0; j < inputs.Length(); j++ {
				input := inputs.Index(j)
				parts := strings.SplitN(input.Get("name").String(), "_", 3)
				if len(parts) == 3 {
					input.Set("name", fmt.Sprintf("fx_%d_%s", i+1, parts[2]))
				}
			}
			ops := row.Call("querySelectorAll", "[data-op]")
			for j := 0; j < ops.Length(); j++ {
				btn := ops.Index(j)
				op := workspaceAttr(btn, "data-op")
				btn.Set("value", fmt.Sprintf("fx-%s-%d", op, i+1))
				btn.Set("disabled", op == "up" && i == 0 || op == "down" && i == n-1 || op == "copy" && n >= limit)
			}
		}
		u.soundChanged()
	}
	u.events.on(add, "click", func(e js.Value) {
		kind := rack.Call("querySelector", "[name=add_kind]").Get("value").String()
		tmpl := rack.Call("querySelector", "template[data-kind='"+kind+"']")
		if !workspacePresent(tmpl) {
			return
		}
		e.Call("preventDefault")
		if list.Get("children").Length() >= limit {
			return
		}
		list.Call("appendChild", tmpl.Get("content").Call("cloneNode", true))
		refresh()
		list.Get("lastElementChild").Call("querySelector", "input[type=number]").Call("focus")
	})
	u.events.on(list, "click", func(e js.Value) {
		btn := elClosest(e.Get("target"), "button[data-op]")
		if !workspacePresent(btn) {
			return
		}
		e.Call("preventDefault")
		row := elClosest(btn, "li")
		switch workspaceAttr(btn, "data-op") {
		case "remove":
			row.Call("remove")
		case "up":
			list.Call("insertBefore", row, row.Get("previousElementSibling"))
		case "down":
			list.Call("insertBefore", row.Get("nextElementSibling"), row)
		case "copy":
			if list.Get("children").Length() >= limit {
				return
			}
			duplicate := row.Call("cloneNode", true)
			row.Call("after", duplicate)
			row = duplicate
		}
		refresh()
		if row.Get("isConnected").Bool() {
			row.Call("querySelector", "input[type=number]").Call("focus")
		} else {
			add.Call("focus")
		}
	})
}

func (u *abPlayer) bindKeys() {
	strip := u.form.Call("querySelector", ".desk-keys")
	if !workspacePresent(strip) {
		return
	}
	strip.Set("hidden", false)
	keys := strip.Call("querySelectorAll", "[data-semitone]")
	base := 60
	u.events.on(strip, "click", func(e js.Value) {
		btn := elClosest(e.Get("target"), "button")
		if !workspacePresent(btn) {
			return
		}
		if delta, err := strconv.Atoi(workspaceAttr(btn, "data-shift")); err == nil {
			base = min(84, max(24, base+12*delta))
			strip.Call("querySelector", "output").Set("textContent", pitchName(base))
			for i := 0; i < keys.Length(); i++ {
				name := pitchName(base + i)
				keys.Index(i).Set("textContent", name)
				keys.Index(i).Call("setAttribute", "aria-label", "Play "+name)
			}
			return
		}
		if offset, err := strconv.Atoi(workspaceAttr(btn, "data-semitone")); err == nil && u.form.Call("reportValidity").Bool() {
			u.tryNote(strip, base+offset)
		}
	})
}

func (u *abPlayer) stopNote() {
	if u.cancelNote != nil {
		u.cancelNote()
		u.cancelNote = nil
	}
	if workspacePresent(u.noteSource) {
		now := u.audio.Get("currentTime").Float()
		u.noteGain.Get("gain").Call("setTargetAtTime", 0, now, 0.003)
		u.noteSource.Call("stop", now+0.018)
		u.noteSource, u.noteGain = js.Undefined(), js.Undefined()
	}
}

// Render on demand through the same graph as Save WAV. Evict the small
// decoded cache on every sound edit. A late response cannot steal a key.
func (u *abPlayer) tryNote(strip js.Value, note int) {
	u.stopNote()
	u.stop(false)
	native := u.root.Call("closest", ".score-tool").Call("querySelectorAll", "audio")
	for i := 0; i < native.Length(); i++ {
		native.Index(i).Call("pause")
	}
	if !workspacePresent(u.audio) {
		u.audio = u.constructor.New(map[string]any{"latencyHint": "interactive"})
	}
	u.audio.Call("resume")
	status := strip.Call("querySelector", "[role=status]")
	play := func(buf js.Value) {
		status.Set("textContent", pitchName(note)+" · Current settings")
		source := u.audio.Call("createBufferSource")
		source.Set("buffer", buf)
		gain := u.audio.Call("createGain")
		gain.Get("gain").Set("value", 0.8)
		source.Call("connect", gain)
		gain.Call("connect", u.audio.Get("destination"))
		source.Call("start", 0)
		u.noteSource, u.noteGain = source, gain
	}
	if buf, ok := u.noteCache[note]; ok {
		play(buf)
		return
	}
	status.Set("textContent", "Rendering "+pitchName(note)+"…")
	form := js.Global().Get("FormData").New(u.form)
	form.Call("delete", "donor")
	form.Call("set", "format", "note")
	form.Call("set", "note", strconv.Itoa(note))
	ctx, cancel := context.WithTimeout(u.ctx, 30*time.Second)
	u.cancelNote = cancel
	go func() {
		defer cancel()
		buf, err := u.fetchNote(ctx, workspaceAttr(strip, "data-url"), form)
		if ctx.Err() == context.Canceled {
			return
		}
		if err != nil || ctx.Err() != nil {
			status.Set("textContent", "Could not play this note. Check your settings and try again.")
			return
		}
		if u.noteCache == nil || len(u.noteCache) >= 6 {
			u.noteCache = map[int]js.Value{}
		}
		u.noteCache[note] = buf
		play(buf)
	}()
}

func (u *abPlayer) fetchNote(ctx context.Context, url string, form js.Value) (js.Value, error) {
	resp, call, err := fetchJS(ctx, url, "POST", nil, form)
	if err != nil {
		return js.Undefined(), err
	}
	if err := checkResponseOKJS(ctx, resp); err != nil {
		return js.Undefined(), err
	}
	data, err := call.await(resp.Call("arrayBuffer"))
	if err != nil || ctx.Err() != nil {
		return js.Undefined(), fmt.Errorf("incomplete note")
	}
	return awaitPromiseJS(ctx, u.audio.Call("decodeAudioData", data))
}
