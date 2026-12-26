//go:build js && wasm

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"syscall/js"
	"time"

	"m31labs.dev/cicada/audioasset"
)

// A long preview uses a single Web Audio clock. Schedule buffers at
// absolute frame positions. Never decode an entire take into
// browser memory. A paused player stops consuming the HTTP stream.
type warpStream struct {
	ctx                                            context.Context
	audio, level, controls, pause, position, clock js.Value
	rate                                           int
	total                                          int64
	seek                                           func(int64)
	scrubbing                                      bool
}

func openWarpStream(ctx context.Context, panel, player js.Value, rate int, total int64, seek func(int64)) (s *warpStream, err error) {
	defer func() {
		if recover() != nil {
			if s != nil {
				s.close()
			}
			s, err = nil, fmt.Errorf("Cannot open the preview audio device.")
		}
	}()
	constructor := js.Global().Get("AudioContext")
	if constructor.Type() != js.TypeFunction {
		constructor = js.Global().Get("webkitAudioContext")
	}
	if constructor.Type() != js.TypeFunction {
		return nil, fmt.Errorf("This browser needs Web Audio to play long previews.")
	}
	control := func(name string) js.Value { return panel.Call("querySelector", "[data-warp-"+name+"]") }
	s = &warpStream{ctx: ctx, controls: control("stream"), pause: control("pause"), position: control("seek"), clock: control("clock"), rate: rate, total: total, seek: seek}
	// Create the context in the click handler so the browser can start it.
	// Prefer the take's rate to avoid one resampling boundary per buffer.
	s.audio = warpContext(constructor, rate)
	s.level = s.audio.Call("createGain")
	s.level.Get("gain").Set("value", player.Get("volume"))
	s.level.Call("connect", s.audio.Get("destination"))
	control("volume").Set("value", player.Get("volume"))
	s.position.Set("max", float64(total-1))
	s.pause.Set("textContent", "Pause")
	s.pause.Set("disabled", false)
	s.controls.Set("hidden", false)
	return s, nil
}

func warpContext(constructor js.Value, rate int) (audio js.Value) {
	defer func() {
		if recover() != nil {
			audio = constructor.New()
		}
	}()
	return constructor.New(map[string]any{"sampleRate": rate})
}

func (s *warpStream) close() {
	s.controls.Set("hidden", true)
	if workspacePresent(s.audio) && s.audio.Get("state").String() != "closed" {
		s.audio.Call("close")
	}
}

func (s *warpStream) toggle() {
	action, label := "suspend", "Resume"
	if s.audio.Get("state").String() != "running" {
		action, label = "resume", "Pause"
	}
	s.pause.Set("disabled", true)
	promise := s.audio.Call(action)
	go func() {
		_, err := awaitPromiseJS(s.ctx, promise)
		if s.ctx.Err() != nil {
			return
		}
		if err == nil {
			s.pause.Set("textContent", label)
		}
		s.pause.Set("disabled", false)
	}()
}

func (s *warpStream) progress(pos int64) {
	if !s.scrubbing {
		s.position.Set("value", float64(pos))
	}
	played, duration := float64(pos)/float64(s.rate), float64(s.total)/float64(s.rate)
	s.clock.Set("textContent", fmt.Sprintf("%.1f / %.1f s", played, duration))
	s.position.Call("setAttribute", "aria-valuetext", fmt.Sprintf("%.1f seconds", played))
}

func (s *warpStream) play(headers map[string]string, request []byte, offset int64, started func()) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("Could not play the clip preview. %v", value)
		}
	}()
	s.progress(offset)
	resp, call, err := fetchJS(s.ctx, "/__clip/preview", methodPost, headers, string(request))
	if err != nil {
		return err
	}
	if err = checkResponseOKJS(s.ctx, resp); err != nil {
		return err
	}
	body := nativeStreamBody{call: call, reader: resp.Get("body").Call("getReader")}
	defer func() {
		if body.err != io.EOF {
			body.Close()
		}
	}()
	expected, err := audioasset.FloatWAVHeader(s.rate, 2, s.total-offset)
	if err != nil {
		return err
	}
	header := make([]byte, len(expected))
	if _, err := io.ReadFull(&body, header); err != nil || !bytes.Equal(expected, header) {
		return fmt.Errorf("The preview does not match the requested timing.")
	}
	block := s.rate / 4
	// Start once the first stereo FloatWriter block arrives at 44.1/48 kHz.
	// Queue at least 1/16 s per buffer at higher rates. Switch to larger
	// buffers once there is a quarter second of audio on the clock.
	const packet = 32768 / 8
	startup := min(block, (s.rate/16+packet-1)/packet*packet)
	data := make([]byte, 8*block)
	plane := make([]byte, 4*block)
	ticks := time.NewTicker(100 * time.Millisecond)
	defer ticks.Stop()
	queued := offset
	rate := float64(s.rate)
	var first float64
	for {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		now := s.audio.Get("currentTime").Float()
		next := first + float64(queued-offset)/rate
		if queued > offset {
			played := min(queued, offset+int64(max(0, now-first)*rate))
			if !s.scrubbing {
				s.progress(played)
			}
			if queued == s.total && now >= next {
				return nil
			}
			if next-now > 1 || queued == s.total || s.audio.Get("state").String() != "running" {
				select {
				case <-ticks.C:
					continue
				case <-s.ctx.Done():
					return s.ctx.Err()
				}
			}
		}
		n := min(block, int(s.total-queued))
		if queued-offset < int64(block) {
			n = min(n, startup)
		}
		if _, err := io.ReadFull(&body, data[:8*n]); err != nil {
			return fmt.Errorf("Preview interrupted after %d frames. %w", queued-offset, err)
		}
		if err := s.ctx.Err(); err != nil {
			return err
		}
		src := s.source(data[:8*n], plane[:4*n])
		now = s.audio.Get("currentTime").Float()
		if queued == offset {
			next = now + .020
			first = next
		} else if next < now {
			// A slow source can exhaust the queue. Resume from the next frame
			// with a fresh lead time. Never drop a block to catch up.
			next = now + .1
			first = next - float64(queued-offset)/rate
		}
		src.Call("start", next)
		if queued == offset {
			if s.audio.Get("state").String() != "running" {
				s.pause.Set("textContent", "Resume")
			}
			started()
		}
		queued += int64(n)
		if queued == s.total {
			var extra [1]byte
			if n, err := body.Read(extra[:]); n != 0 || err != io.EOF {
				return fmt.Errorf("Preview ended at an unexpected length.")
			}
		}
	}
}

// Copy the IEEE float bytes directly into Web Audio's planar buffers.
// No sample passes through a Go to JavaScript number conversion.
func (s *warpStream) source(pcm, plane []byte) js.Value {
	buffer := s.audio.Call("createBuffer", 2, len(plane)/4, s.rate)
	uint8 := js.Global().Get("Uint8Array")
	for channel := range 2 {
		for i := 0; i < len(plane); i += 4 {
			start := i*2 + channel*4
			copy(plane[i:i+4], pcm[start:start+4])
		}
		values := buffer.Call("getChannelData", channel)
		target := uint8.New(values.Get("buffer"), values.Get("byteOffset"), len(plane))
		js.CopyBytesToJS(target, plane)
	}
	src := s.audio.Call("createBufferSource")
	src.Set("buffer", buffer)
	src.Call("connect", s.level)
	return src
}
