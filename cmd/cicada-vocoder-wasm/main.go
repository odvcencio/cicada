// Command cicada-vocoder-wasm exposes a fixed mono scratch buffer and one
// processor per WebAssembly instance for the portable vocoder instrument.
package main

import (
	"unsafe"

	"m31labs.dev/cicada/kernel/fx/vocoder"
)

var (
	voice       vocoder.Processor
	buffer      [4096]float32
	initialized bool
)

//go:wasmexport configure
func configure(rate, root, chord, wave, mix, attack, release, brightness, clarity int32) uint32 {
	s := vocoder.Settings{Root: int(root), Chord: int(chord), Wave: int(wave), Mix: int(mix), Attack: int(attack), Release: int(release), Brightness: int(brightness), Clarity: int(clarity)}
	if !s.Valid() {
		return 0
	}
	if rate == 0 && initialized {
		voice.Configure(s)
	} else if rate >= 16000 && rate <= 192000 {
		voice.Init(int(rate), s)
		initialized = true
	} else {
		return 0
	}
	return uint32(uintptr(unsafe.Pointer(&buffer[0])))
}

//go:wasmexport process
func process(frames uint32) {
	if !initialized || frames > uint32(len(buffer)) {
		return
	}
	for i := range frames {
		buffer[i] = voice.Tick(buffer[i])
	}
}

func main() {}
