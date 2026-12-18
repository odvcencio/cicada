//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"syscall/js"

	"m31labs.dev/cicada/internal/vocalstudio/format"
	"m31labs.dev/cicada/kernel/fx/vocoder"
	enginewasm "m31labs.dev/gosx/engine/wasm"
)

func readVoiceFiles(ctx context.Context, files js.Value) (format.Session, error) {
	s := format.Session{Schema: format.Schema, Seed: 2112, Duration: 8000, Bank: map[string][]format.Take{}}
	var recipe js.Value
	for i := 0; i < files.Length(); i++ {
		f := files.Index(i)
		name := f.Get("name").String()
		if strings.HasSuffix(strings.ToLower(name), ".json") {
			if workspacePresent(recipe) || f.Get("size").Int() > 1<<20 {
				return s, fmt.Errorf("choose one session under 1 MiB")
			}
			recipe = f
			continue
		}
		if !strings.HasSuffix(strings.ToLower(name), ".wav") {
			return s, fmt.Errorf("choose WAV takes and a session JSON")
		}
		key, _, _ := strings.Cut(name[:len(name)-4], "#")
		if len(s.Bank[key]) == 0 {
			s.Cues = append(s.Cues, format.Cue{Voice: key, At: 2000 * len(s.Cues)})
			s.Duration = min(60000, max(s.Duration, len(s.Cues)*2000+2000))
		}
		s.Bank[key] = append(s.Bank[key], format.Take{File: name})
	}
	if workspacePresent(recipe) {
		data, err := awaitPromiseJS(ctx, recipe.Call("text"))
		if err != nil {
			return s, err
		}
		return format.Parse(strings.NewReader(data.String()))
	}
	return s, s.Validate()
}

func mountVocalStudio(host enginewasm.Context) (enginewasm.Handle, error) {
	form := host.Mount().Call("querySelector", ".vocal-director")
	if !workspacePresent(form) {
		return nil, fmt.Errorf("missing vocal controls")
	}
	get := func(selector string) js.Value { return form.Call("querySelector", selector) }
	field := func(key string) js.Value { return get("[name=" + key + "]") }
	status, player, save := get("[role=status]"), get("audio"), get("a[download=\"performance.wav\"]")
	selectCue, files := field("cue"), field("takes")
	doc, urls := js.Global().Get("document"), js.Global().Get("URL")
	var events eventBinder
	var s format.Session
	var src string
	var generation int
	ctx, cancel := context.WithCancel(context.Background())
	say := func(msg string) { status.Set("textContent", msg) }
	clear := func() {
		generation++
		player.Call("pause")
		if src != "" {
			urls.Call("revokeObjectURL", src)
			src = ""
		}
		player.Call("removeAttribute", "src")
		save.Set("hidden", true)
	}
	selected := func() int { return selectCue.Get("selectedIndex").Int() }
	vc := func(name string) js.Value { return field("vc" + name) }
	enabled := field("vocoderEnabled")
	enabled.Set("disabled", true)
	disableVocoder := func(off bool) {
		vc("Preset").Set("disabled", off)
		for key := range vocoderValues(&vocoder.Settings{}) {
			vc(key).Set("disabled", off)
		}
	}
	disableVocoder(true)
	sample := field("sample")
	syncTake := func(show bool) {
		i, j := selected(), sample.Get("selectedIndex").Int()
		if i < 0 || i >= len(s.Cues) {
			return
		}
		bank := s.Bank[s.Cues[i].Voice]
		if j < 0 || j >= len(bank) {
			return
		}
		for key, p := range map[string]*int{"root": &bank[j].Root, "intensity": &bank[j].Velocity} {
			el := field(key)
			if show {
				el.Set("value", strconv.Itoa(*p))
			} else if n, err := strconv.Atoi(el.Get("value").String()); err == nil {
				*p = n
			}
		}
	}
	events.on(sample, "change", func(js.Value) { syncTake(true) })
	syncCue := func(show bool) {
		i := selected()
		if i < 0 || i >= len(s.Cues) {
			return
		}
		c := &s.Cues[i]
		if show {
			sample.Call("replaceChildren")
			for _, take := range s.Bank[c.Voice] {
				opt := doc.Call("createElement", "option")
				opt.Set("textContent", take.File)
				sample.Call("appendChild", opt)
			}
			c.People = max(1, c.People)
			if c.Length == 0 {
				c.Length = 100
			}
			settings := vocoder.Default()
			if c.Vocoder != nil {
				settings = *c.Vocoder
			}
			setVocoderFields(vc, settings)
			enabled.Set("checked", c.Vocoder != nil)
			disableVocoder(c.Vocoder == nil)
		}
		for k, p := range map[string]*int{
			"duration_ms": &s.Duration, "stadium_pct": &s.Room, "at_ms": &c.At, "start_ms": &c.Start, "end_ms": &c.End, "gain_db": &c.Gain, "note": &c.Note, "velocity": &c.Velocity, "cents": &c.Pitch, "length_pct": &c.Length, "people": &c.People, "pan": &c.Pan, "width": &c.Width, "detune": &c.Detune, "spread_ms": &c.Spread} {
			el := field(k)
			if show {
				el.Set("value", strconv.Itoa(*p))
			} else if n, err := strconv.Atoi(el.Get("value").String()); err == nil {
				*p = n
			}
		}
		if show {
			field("channel").Set("selectedIndex", map[bool]int{true: 1}[c.PA])
		} else {
			c.PA = field("channel").Get("selectedIndex").Int() == 1
		}
		syncTake(show)
		selectCue.Get("options").Index(i).Set("textContent", fmt.Sprintf("%02d · %s · %d ms", i+1, c.Voice, c.At))
	}
	refresh := func(idx int) {
		selectCue.Call("replaceChildren")
		for i, c := range s.Cues {
			opt := doc.Call("createElement", "option")
			opt.Set("textContent", fmt.Sprintf("%02d · %s · %d ms", i+1, c.Voice, c.At))
			selectCue.Call("appendChild", opt)
		}
		selectCue.Set("selectedIndex", idx)
		enabled.Set("disabled", idx < 0)
		if idx < 0 {
			enabled.Set("checked", false)
			disableVocoder(true)
		}
		syncCue(true)
	}
	type madeTake struct {
		name string
		blob js.Value
	}
	var takes []madeTake
	var takeURLs []string
	resetTakes := func() {
		for _, url := range takeURLs {
			urls.Call("revokeObjectURL", url)
		}
		takes = nil
		takeURLs = nil
		if link := get("[data-speech-download]"); workspacePresent(link) {
			link.Set("hidden", true)
		}
	}
	if speak := field("speak"); workspacePresent(speak) {
		state := get("[data-speech-state]")
		link := get("[data-speech-download]")
		events.on(speak, "click", func(js.Value) {
			text := strings.TrimSpace(field("script").Get("value").String())
			if len(text) == 0 || len(text) > 360 {
				state.Set("textContent", "Enter a line of 1–360 bytes.")
				return
			}
			speak.Set("disabled", true)
			files.Set("disabled", true)
			state.Set("textContent", "Generating locally with Eos…")
			data := js.Global().Get("FormData").New()
			data.Call("set", "csrf_token", field("csrf_token").Get("value"))
			data.Call("set", "script", text)
			go func() {
				defer func() {
					if ctx.Err() == nil {
						speak.Set("disabled", false)
						files.Set("disabled", false)
					}
				}()
				resp, _, err := fetchJS(ctx, "/media/vocals/v1/speech", "POST", nil, data)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					state.Set("textContent", err.Error())
					return
				}
				if !resp.Get("ok").Bool() {
					msg, _ := awaitPromiseJS(ctx, resp.Call("text"))
					if ctx.Err() == nil {
						state.Set("textContent", msg.String())
					}
					return
				}
				blob, err := awaitPromiseJS(ctx, resp.Call("blob"))
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					state.Set("textContent", err.Error())
					return
				}
				// A new phrase goes after the latest start. Preserve mappings and edits.
				if s.Bank == nil {
					s = format.Session{Schema: format.Schema, Seed: 2112, Duration: 8000, Bank: map[string][]format.Take{}}
				}
				at := 0
				for _, c := range s.Cues {
					gap := 3000
					for _, t := range takes {
						if t.name == s.Bank[c.Voice][0].File {
							gap = (t.blob.Get("size").Int()-44)/96 + 300
						}
					}
					at = max(at, c.At+gap)
				}
				key := fmt.Sprintf("eos-%d", int64(js.Global().Get("Date").Call("now").Float()))
				name := key + ".wav"
				url := urls.Call("createObjectURL", blob).String()
				takeURLs = append(takeURLs, url)
				link.Set("download", name)
				link.Set("href", url)
				link.Set("hidden", false)
				link.Set("textContent", "Save "+name)
				clear()
				player.Set("src", url)
				count := 0
				for _, v := range s.Bank {
					count += len(v)
				}
				if at >= 60000 || len(s.Cues) >= 256 || count >= 128 {
					state.Set("textContent", "Session full. Save this WAV to use in another session.")
					return
				}
				takes = append(takes, madeTake{name, blob})
				s.Bank[key] = []format.Take{{File: name}}
				s.Cues = append(s.Cues, format.Cue{Voice: key, At: at})
				s.Duration = min(60000, max(s.Duration, at+(blob.Get("size").Int()-44)/96+1000))
				refresh(len(s.Cues) - 1)
				state.Set("textContent", "Added “"+text+"” · save this take before generating the next line.")
				say("Dry take ready. Press play or render the mix.")
			}()
		})
	}
	events.on(files, "change", func(js.Value) {
		resetTakes()
		clear()
		s = format.Session{}
		refresh(-1)
		id := generation
		list := files.Get("files")
		go func() {
			next, err := readVoiceFiles(ctx, list)
			if id != generation || ctx.Err() != nil {
				return
			}
			if err != nil {
				say(err.Error())
				return
			}
			s = next
			refresh(0)
			say(fmt.Sprintf("%d phrases · %d voices in bank", len(s.Cues), len(s.Bank)))
		}()
	})
	events.on(selectCue, "change", func(js.Value) { syncCue(true) })
	events.on(form, "input", func(e js.Value) {
		el := e.Get("target")
		name := el.Get("name").String()
		if name == "script" {
			return
		}
		if el.Equal(selectCue) || el.Equal(files) || el.Equal(sample) {
			return
		}
		clear()
		if el.Equal(enabled) || strings.HasPrefix(name, "vc") {
			i := selected()
			if i < 0 || i >= len(s.Cues) {
				return
			}
			active := enabled.Get("checked").Bool()
			disableVocoder(!active)
			if !active {
				s.Cues[i].Vocoder = nil
			} else {
				if !el.Equal(enabled) {
					applyVocoderPreset(vc, el)
				}
				// Assign a new value so editing a duplicate never changes the original.
				var settings vocoder.Settings
				for key, p := range vocoderValues(&settings) {
					*p, _ = strconv.Atoi(vc(key).Get("value").String())
				}
				s.Cues[i].Vocoder = &settings
			}
		} else {
			syncCue(false)
		}
		say("Edited · render to hear changes.")
	})
	events.on(field("omit"), "click", func(js.Value) {
		i := selected()
		if i < 0 || len(s.Cues) <= 1 {
			say("Keep at least one phrase.")
			return
		}
		s.Cues = append(s.Cues[:i], s.Cues[i+1:]...)
		clear()
		refresh(min(i, len(s.Cues)-1))
		say("Phrase removed. The sample stays in the bank.")
	})
	events.on(field("repeat"), "click", func(js.Value) {
		i := selected()
		if i < 0 || len(s.Cues) >= 256 {
			return
		}
		c := s.Cues[i]
		c.At += 2000
		if c.At >= 60000 {
			say("Choose an earlier phrase.")
			return
		}
		s.Duration = min(60000, max(s.Duration, c.At+3000))
		s.Cues = append(s.Cues, c)
		clear()
		refresh(len(s.Cues) - 1)
		say("Phrase duplicated.")
	})
	recipe := func() string {
		if !form.Call("reportValidity").Bool() {
			return ""
		}
		if err := s.Validate(); err != nil {
			say(err.Error())
			return ""
		}
		b, _ := json.MarshalIndent(s, "", "  ")
		return string(b)
	}
	events.on(field("save"), "click", func(js.Value) {
		text := recipe()
		if text == "" {
			return
		}
		a := doc.Call("createElement", "a")
		a.Set("download", "session.json")
		a.Set("href", "data:application/json;charset=utf-8,"+js.Global().Call("encodeURIComponent", text).String())
		a.Call("click")
	})
	events.on(form, "submit", func(e js.Value) {
		e.Call("preventDefault")
		text := recipe()
		if text == "" {
			return
		}
		clear()
		id := generation
		body := js.Global().Get("FormData").New(form)
		body.Call("delete", "script")
		if field("speak").Truthy() && field("speak").Get("disabled").Bool() {
			say("Wait for the voice take to finish.")
			return
		}
		if files.Get("files").Length() == 0 {
			body.Call("delete", "takes")
		}
		for _, v := range takes {
			body.Call("append", "takes", v.blob, v.name)
		}
		body.Call("set", "session", text)
		say("Rendering…")
		go func() {
			resp, _, err := fetchJS(ctx, "/media/vocals/v1", "POST", nil, body)
			if ctx.Err() != nil || id != generation {
				return
			}
			if err != nil {
				say(err.Error())
				return
			}
			if !resp.Get("ok").Bool() {
				msg, _ := awaitPromiseJS(ctx, resp.Call("text"))
				if ctx.Err() == nil && id == generation {
					say(msg.String())
				}
				return
			}
			blob, err := awaitPromiseJS(ctx, resp.Call("blob"))
			if ctx.Err() != nil || id != generation {
				return
			}
			if err != nil {
				say(err.Error())
				return
			}
			src = urls.Call("createObjectURL", blob).String()
			player.Set("src", src)
			save.Set("href", src)
			save.Set("hidden", false)
			say("Ready · 48 kHz / 24-bit stereo")
		}()
	})
	return enginewasm.HandleFunc(func() { cancel(); events.releaseAll(); clear(); resetTakes() }), nil
}
