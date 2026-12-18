package main

import "m31labs.dev/cicada/kernel/fx/vocoder"

// Only mixStudioMonitor may touch these fields after publication. The recorder
// receives unprocessed samples, even when a singer monitors through the synth.
type studioMonitorVoice struct {
	settings vocoder.Settings
	dsp      vocoder.Processor
}

func validMonitorRate(rate int) bool { return rate >= 16000 && rate <= 192000 }

// Allocate on the control thread. Never resume a frozen envelope after mute.
func (m *studioAudioMonitor) prepareVoice(rate int, previous *studioAudioMonitor) {
	m.voice = nil
	if !m.VocoderEnabled || m.Muted || m.Gain == 0 || m.Vocoder.Mix == 0 {
		return
	}
	if previous != nil && previous.voice != nil && previous.Mode == m.Mode {
		m.voice = previous.voice
		return
	}
	m.voice = &studioMonitorVoice{settings: m.Vocoder}
	m.voice.dsp.Init(rate, m.Vocoder)
}
