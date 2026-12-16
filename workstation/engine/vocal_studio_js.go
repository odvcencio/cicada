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
	status, player, save := get("[role=status]"), get("audio"), get("a[download]")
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
		syncCue(true)
	}
	events.on(files, "change", func(js.Value) {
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
		if el.Equal(selectCue) || el.Equal(files) || el.Equal(sample) {
			return
		}
		clear()
		syncCue(false)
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
	return enginewasm.HandleFunc(func() { cancel(); events.releaseAll(); clear() }), nil
}
