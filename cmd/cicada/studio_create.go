package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/notation"
)

type createStarterMeta struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Genre       string   `json:"genre"`
	BPM         int      `json:"bpm"`
	Key         string   `json:"key"`
	Description string   `json:"description"`
	Tracks      []string `json:"tracks"`
}

type createStarter struct {
	createStarterMeta
	Source string `json:"-"`
}

var createStarters = []createStarter{
	{
		createStarterMeta: createStarterMeta{
			ID:          "midnight-lofi",
			Title:       "Midnight Lo-Fi",
			Genre:       "Lo-Fi Beats",
			BPM:         82,
			Key:         "A minor",
			Description: "Swung boom-bap pocket, dusty Rhodes 9ths, warm sub-bass, and tape echo glue.",
			Tracks:      []string{"drums", "bass", "keys", "pad"},
		},
		Source: `cicada 2

title "Midnight Lo-Fi"
tempo 82
key a minor

fx room reverb { size = 0.85 decay = 1.4s damp = 4800Hz highpass = 220Hz predelay = 18ms mix = 1 }
fx hall reverb { size = 1.2 decay = 2.6s damp = 4000Hz highpass = 260Hz predelay = 28ms mix = 1 }
fx tape_echo tape { time = 1/8. feedback = 0.24 wow = 0.45 flutter = 0.22 saturation = 0.28 damp = 3200Hz highpass = 240Hz }
fx drum_snap transient { attack = 2dB sustain = -0.5dB fast = 2ms slow = 24ms release = 75ms }
fx bass_warm eq { type = lowpass frequency = 620Hz q = 0.707 }
fx keys_hp eq { type = highpass frequency = 210Hz q = 0.707 }
fx pad_hp eq { type = highpass frequency = 250Hz q = 0.707 }
fx pad_sc comp { threshold = -18dB ratio = 2.5 knee = 6dB attack = 6ms release = 140ms makeup = 1dB mix = 0.6 sidechain = drums }
fx pad_wide width { amount = 1.3 bass_mono = 220Hz }
fx soft_clip drive { shape = soft gain = 1.5dB tone = 11000Hz mix = 0.45 }
fx glue comp { threshold = -16dB ratio = 2 knee = 6dB attack = 24ms release = 180ms makeup = 4dB mix = 0.65 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 120ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -10dB
  send room = -14dB
  bd_tune = 46Hz
  bd_decay = 250ms
  bd_click = 0.14
  bd_drive = 0.22
  sd_tune = 0.9
  sd_tone = 0.72
  sd_decay = 120ms
  sd_snappy = 130ms
  ch_tone = 5600Hz
  ch_decay = 36ms
  ch_level = -8dB
  oh_tone = 5800Hz
  oh_decay = 180ms
  oh_level = -10dB
  rs_level = -8dB
}

track bass fm_bass {
  octave = 2
  voices = 2
  level = -2dB
  insert = bass_warm
  op3_level = 1.4
  op4_level = 0.4
  op1_decay = 1200ms
  op1_release = 140ms
}

track keys tine_ep {
  out = synth_bus
  octave = 4
  voices = 6
  level = -3dB
  pan = -0.1
  insert = keys_hp
  send room = -11dB
  send tape_echo = -15dB
  hammer_felt = 0.74
  pickup_distance = 0.84
  release = 320ms
  drive = 0.08
  tremolo = 0.16
  tremolo_rate = 1.3Hz
  auto_pan = 0.2
}

track pad soft_pad {
  out = synth_bus
  octave = 4
  voices = 6
  level = -7dB
  pan = 0.1
  insert = pad_hp -> pad_sc -> pad_wide
  send hall = -10dB
  sub = 0
  cutoff = 920Hz
  attack = 260ms
  release = 800ms
  chorus = 0.55
}

pattern beat_intro drums {
  swing = 58%
  bd: X... .... .... .... | X... .... .... ..x4.
  ch: x5.x3. x6.x3. x5.x3. x6.x3. | x5.x3. x6.x3. x5.x3. x6.x4.
  rs: .... .... ..x4. .... | .... .... ..x4. ....
}

pattern beat drums {
  swing = 58%
  bd: X... ..x6. .... .x5.. | X... ..x6. .x4.. .x5..
  sd: .... X... .x3.. x9... | .... X... .x3.. X..x3
  ch: x6.x3. x7.x4. x6.x3. x7.x4. | x6.x3. x7.x4. x6.x3. x7.x5.
  rs: .... .... ..x4. .... | .... .... ..x4. ....
}

pattern bass_a {
  swing = 58%
  1 - . . 1 . 5, . 6, - . . 5, - . .
  velocity: 108 . . . 84 . 88 . 104 . . . 94 . . .
}

pattern chords_a {
  swing = 58%
  [3 5 7 2'] - - - - - - . [1 3 5 7] - - - - - - .
  velocity: 92 . . . . . . . 84 . . . . . . .
}

pattern chords_b {
  swing = 58%
  [6, 1 3 5] - - - - - - . [7, 2 4 6] - - - - - - .
  velocity: 90 . . . . . . . 86 . . . . . . .
}

pattern pad_a {
  [1 3 5] - - - - - - - [6, 1 3] - - - - - - -
  velocity: 78 . . . . . . . 74 . . . . . . .
}

scene intro { drums = beat_intro bass = bass_a keys = chords_a pad = pad_a }
scene chill { drums = beat bass = bass_a keys = chords_a pad = pad_a }
scene glow { drums = beat bass = bass_a keys = chords_b pad = pad_a }

automate pad.cutoff {
  @1.1.1 720Hz
  @9.1.1 1380Hz linear
  @16.4.4 860Hz linear
}

song { intro*4 chill*6 glow*6 }

master { insert = soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "acid-warehouse",
			Title:       "Acid Warehouse",
			Genre:       "Acid Techno",
			BPM:         128,
			Key:         "C minor",
			Description: "Saturated 303 bassline anchored by tight punch drums, dark 7th stabs, and bus glue.",
			Tracks:      []string{"drums", "bass", "keys", "pad"},
		},
		Source: `cicada 2

title "Acid Warehouse"
tempo 128
key c minor

fx room reverb { size = 0.92 decay = 1.4s damp = 5400Hz highpass = 240Hz predelay = 16ms mix = 1 }
fx hall reverb { size = 1.3 decay = 3s damp = 4400Hz highpass = 280Hz predelay = 28ms mix = 1 }
fx echo delay { time = 1/8. feedback = 0.28 damp = 4200Hz pingpong = true width = 0.9 highpass = 260Hz mix = 1 }
fx drum_snap transient { attack = 3dB sustain = -1dB fast = 1.5ms slow = 22ms release = 70ms }
fx acid_drive drive { shape = soft gain = 11dB tone = 4600Hz mix = 0.7 }
fx acid_comp comp { threshold = -18dB ratio = 3 knee = 4dB attack = 6ms release = 90ms makeup = 6dB mix = 0.9 }
fx keys_hp eq { type = highpass frequency = 240Hz q = 0.707 }
fx pad_hp eq { type = highpass frequency = 260Hz q = 0.707 }
fx pad_sc comp { threshold = -16dB ratio = 3.5 knee = 4dB attack = 3ms release = 100ms makeup = 1dB mix = 0.75 sidechain = drums }
fx pad_wide width { amount = 1.35 bass_mono = 220Hz }
fx soft_clip drive { shape = soft gain = 2dB tone = 12000Hz mix = 0.5 }
fx glue comp { threshold = -15dB ratio = 2.2 knee = 6dB attack = 18ms release = 140ms makeup = 4dB mix = 0.65 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 110ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -14dB
  send room = -16dB
  bd_tune = 52Hz
  bd_decay = 195ms
  bd_sweep = 4.6
  bd_sweep_time = 24ms
  bd_click = 0.32
  bd_drive = 0.34
  sd_tune = 1.05
  sd_decay = 95ms
  sd_snappy = 140ms
  ch_tone = 8200Hz
  ch_decay = 28ms
  ch_metal = on
  ch_level = -7dB
  oh_tone = 8000Hz
  oh_decay = 160ms
  oh_metal = on
  oh_level = -9dB
  cp_tone = 1200Hz
  cp_decay = 105ms
  cp_level = -7dB
}

track bass acid {
  octave = 2
  cutoff = 760Hz
  reso = 0.62
  envmod = 0.68
  decay = 320ms
  accent = 0.85
  drive = 0.35
  sub = 0.45
  level = 2dB
  insert = acid_drive -> acid_comp
  send echo = -16dB
}

track keys poly_keys {
  out = synth_bus
  octave = 3
  voices = 6
  level = 1dB
  insert = keys_hp
  send room = -11dB
  send echo = -14dB
  saw = 0.55
  pulse = 0.45
  sub = 0
  detune = 8
  cutoff = 1200Hz
  resonance = 0.2
  filter_env = 1.5
  attack = 8ms
  decay = 280ms
  amp_sustain = 0.22
  release = 220ms
  chorus = 0.35
}

track pad soft_pad {
  out = synth_bus
  octave = 4
  voices = 6
  level = -6dB
  insert = pad_hp -> pad_sc -> pad_wide
  send hall = -10dB
  sub = 0
  cutoff = 900Hz
  attack = 180ms
  release = 620ms
  chorus = 0.5
}

pattern beat_intro drums {
  swing = 54%
  bd: X... X... X... X... | X... X... X... X..x5
  ch: ..x6. ..x5. ..x6. ..x5. | ..x6. ..x5. ..x6. ..x6.
  oh: .... .... ..x4. .... | .... .... ..x4. ....
}

pattern beat drums {
  swing = 54%
  bd: X... X... X... X... | X... X... X... X..x6
  sd: .... x8... .... x8... | .... x8... .... x8...
  cp: .... x7... .... x7... | .... x7... ..x4. x7...
  ch: x3.x7. x3.x6. x3.x7. x3.x6. | x3.x7. x3.x6. x3.x7. x4.x7.
  oh: ..x5. ..x5. ..x6. ..x5. | ..x5. ..x5. ..x6. ..x6.
}

pattern acid_riff {
  swing = 54%
  1^ . 1~ 3 . 5^ . 1 . 7,~ 5 . 3~ 5 . 1
}

pattern stab_intro {
  swing = 54%
  [1 3 5 7] - . . . . . . . . . . . . . .
  velocity: 74 . . . . . . . . . . . . . . .
}

pattern stab {
  swing = 54%
  [1 3 5] - . . . . . . [1 3 5 7] - . . [1 3 5] - . .
  velocity: 108 . . . . . . . 94 . . . 92 . . .
}

pattern pad_drone {
  [1 3 5] - - - - - - - [1 3 5 7] - - - - - - -
  velocity: 82 . . . . . . . 78 . . . . . . .
}

scene strip { drums = beat_intro bass = acid_riff keys = stab_intro pad = pad_drone }
scene drive { drums = beat bass = acid_riff keys = stab pad = pad_drone }

automate pad.cutoff {
  @1.1.1 650Hz
  @9.1.1 2100Hz linear
  @16.4.4 1150Hz linear
}

song { strip*4 drive*12 }

master { insert = soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "dreamy-synthpop",
			Title:       "Dreamy Synthpop",
			Genre:       "Synthpop",
			BPM:         112,
			Key:         "D major",
			Description: "Warm-filtered polysynth 7th chords, swung octave pulse bass, and airy pop drums.",
			Tracks:      []string{"drums", "bass", "keys", "strings"},
		},
		Source: `cicada 2

title "Dreamy Synthpop"
tempo 112
key d major

fx room reverb { size = 1.02 decay = 1.8s damp = 5600Hz highpass = 240Hz predelay = 20ms mix = 1 }
fx hall reverb { size = 1.32 decay = 3.1s damp = 5200Hz highpass = 260Hz predelay = 30ms mix = 1 }
fx echo delay { time = 1/8. feedback = 0.28 damp = 4400Hz pingpong = true width = 1 highpass = 260Hz mix = 1 }
fx drum_snap transient { attack = 2dB sustain = 0dB fast = 2ms slow = 24ms release = 80ms }
fx keys_hp eq { type = highpass frequency = 230Hz q = 0.707 }
fx strings_hp eq { type = highpass frequency = 260Hz q = 0.707 }
fx strings_sc comp { threshold = -17dB ratio = 2.8 knee = 6dB attack = 5ms release = 120ms makeup = 1dB mix = 0.65 sidechain = drums }
fx strings_wide width { amount = 1.35 bass_mono = 220Hz }
fx air eq { type = high_shelf frequency = 9kHz q = 0.707 gain = 1dB }
fx soft_clip drive { shape = soft gain = 1.5dB tone = 12500Hz mix = 0.45 }
fx glue comp { threshold = -16dB ratio = 1.8 knee = 6dB attack = 26ms release = 175ms makeup = 4dB mix = 0.6 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 130ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -10dB
  send room = -13dB
  bd_tune = 55Hz
  bd_decay = 230ms
  bd_click = 0.24
  sd_tune = 1.04
  sd_decay = 135ms
  sd_snappy = 200ms
  ch_tone = 7800Hz
  ch_decay = 36ms
  ch_level = -8dB
  oh_decay = 210ms
  oh_level = -10dB
  cp_level = -8dB
}

track bass fm_bass {
  octave = 2
  voices = 2
  level = -1dB
  op3_level = 2.0
  op4_level = 0.8
  op1_decay = 1000ms
  op1_release = 110ms
}

track keys poly_keys {
  out = synth_bus
  octave = 4
  voices = 6
  level = -5dB
  pan = -0.1
  insert = keys_hp
  send room = -11dB
  send echo = -14dB
  saw = 0.6
  pulse = 0.45
  pwm = 0.18
  detune = 9
  cutoff = 1350Hz
  resonance = 0.18
  filter_env = 1.3
  attack = 18ms
  decay = 620ms
  amp_sustain = 0.55
  release = 460ms
  chorus = 0.45
}

track strings string_machine {
  out = synth_bus
  octave = 4
  voices = 6
  level = -7dB
  pan = 0.14
  insert = strings_hp -> strings_sc -> strings_wide
  send hall = -9dB
  cutoff = 1800Hz
  attack = 140ms
  release = 680ms
  ensemble = 0.55
}

pattern beat_verse drums {
  swing = 55%
  bd: X... .... X... .... | X... .... X... ..x4.
  sd: .... X... .... X... | .... X... .... X...
  ch: x6.x3. x7.x3. x6.x3. x7.x4. | x6.x3. x7.x3. x6.x3. x7.x5.
}

pattern beat_lift drums {
  swing = 55%
  bd: X... ..x5. X... .... | X... ..x5. X... ..x4.
  sd: .... X... .... X... | .... X... .x3.. X...
  cp: .... x6... .... x6... | .... x6... .... x7...
  ch: x6.x4. x7.x4. x6.x4. x7.x5. | x6.x4. x7.x4. x6.x4. x8.x5.
  oh: .... .... ..x4. .... | .... .... ..x5. ....
}

pattern pulse {
  swing = 55%
  1 . 1' . 5, . 5 . 6, . 6 . 4, . 4 .
  velocity: 114 . 80 . 106 . 76 . 110 . 78 . 102 . 74 .
}

pattern hook_chords {
  swing = 55%
  [1 3 5 7] - - - [5, 7, 2 3] - - - [6, 1 3 5] - - - [4, 6, 1 3] - - -
  velocity: 94 . . . 86 . . . 92 . . . 84 . . .
}

pattern lift_chords {
  swing = 55%
  [1 3 5 7] - . [1 3 5 7] [5, 7, 2 3] - . [5, 7, 2 3] [6, 1 3 5] - . [6, 1 3 5] [4, 6, 1 3] - - -
  velocity: 100 . . 78 92 . . 74 96 . . 78 88 . . .
}

pattern string_wash {
  [1 5] - - - [5, 2] - - - [6, 3] - - - [4, 1] - - -
  velocity: 80 . . . 76 . . . 80 . . . 74 . . .
}

scene verse { drums = beat_verse bass = pulse keys = hook_chords strings = string_wash }
scene lift { drums = beat_lift bass = pulse keys = lift_chords strings = string_wash }

automate strings.cutoff {
  @1.1.1 1300Hz
  @9.1.1 3400Hz linear
  @16.4.4 1900Hz linear
}

song { verse*8 lift*8 }

master { insert = air -> soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "warm-acoustic",
			Title:       "Warm Acoustic",
			Genre:       "Acoustic Chill",
			BPM:         96,
			Key:         "G major",
			Description: "Intimate plucked arpeggios, brushed rim-shot swing, warm piano 7ths, and upright bass.",
			Tracks:      []string{"drums", "bass", "guitar", "keys", "strings"},
		},
		Source: `cicada 2

title "Warm Acoustic"
tempo 96
key g major

fx room reverb { size = 0.92 decay = 1.5s damp = 4600Hz highpass = 220Hz predelay = 18ms mix = 1 }
fx hall reverb { size = 1.25 decay = 2.6s damp = 4200Hz highpass = 260Hz predelay = 28ms mix = 1 }
fx echo delay { time = 1/8. feedback = 0.2 damp = 3600Hz pingpong = true width = 0.7 highpass = 240Hz mix = 1 }
fx drum_snap transient { attack = 1.5dB sustain = -0.5dB fast = 2ms slow = 25ms release = 80ms }
fx bass_warm eq { type = lowpass frequency = 950Hz q = 0.707 }
fx guitar_hp eq { type = highpass frequency = 280Hz q = 0.707 }
fx piano_warm eq { type = lowpass frequency = 3200Hz q = 0.707 }
fx piano_hp eq { type = highpass frequency = 240Hz q = 0.707 }
fx strings_hp eq { type = highpass frequency = 280Hz q = 0.707 }
fx strings_wide width { amount = 1.25 bass_mono = 220Hz }
fx soft_clip drive { shape = soft gain = 1dB tone = 11500Hz mix = 0.4 }
fx glue comp { threshold = -16dB ratio = 1.8 knee = 6dB attack = 28ms release = 180ms makeup = 4dB mix = 0.55 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 140ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -7dB
  send room = -12dB
  bd_tune = 56Hz
  bd_decay = 180ms
  bd_click = 0.22
  bd_level = -8dB
  sd_tune = 1.0
  sd_mix = 0.55
  sd_snappy = 120ms
  sd_decay = 95ms
  sd_level = -3dB
  ch_tone = 5600Hz
  ch_decay = 34ms
  ch_level = -9dB
  rs_level = -6dB
}

track bass fm_bass {
  octave = 2
  voices = 2
  level = -2dB
  insert = bass_warm
  op3_level = 1.9
  op4_level = 0.6
  op1_decay = 1600ms
  op1_release = 160ms
}

track guitar tine_bell {
  out = synth_bus
  octave = 4
  voices = 6
  level = -3dB
  pan = -0.22
  insert = guitar_hp
  send room = -9dB
  send echo = -15dB
  pickup_position = 0.28
  hammer_felt = 0.58
  release = 280ms
}

track keys piano {
  out = synth_bus
  octave = 4
  level = -5dB
  pan = 0.16
  insert = piano_hp -> piano_warm
  send room = -9dB
}

track strings string_machine {
  out = synth_bus
  octave = 4
  voices = 4
  level = -8dB
  insert = strings_hp -> strings_wide
  send hall = -10dB
  cutoff = 1750Hz
  attack = 160ms
  release = 700ms
  ensemble = 0.42
}

pattern brush drums {
  swing = 56%
  bd: X... .... x6... .x4.. | X... .... x6... .x5..
  sd: .... x6... .... x6... | .... x6... .x3.. x6...
  rs: .... x4... .... .... | .... x4... .... ..x3.
  ch: x5.x3. x6.x3. x5.x3. x6.x4. | x5.x3. x6.x3. x5.x3. x7.x4.
}

pattern root_line {
  swing = 56%
  1 - . . 5, - . . 6, - . . 4, - . .
  velocity: 106 . . . 96 . . . 102 . . . 94 . . .
}

pattern pluck {
  swing = 56%
  1 . 3 . 5 . 3 . 6, . 1 . 4 . 1 .
  velocity: 100 . 76 . 96 . 78 . 102 . 80 . 98 . 76 .
}

pattern piano_pad {
  swing = 56%
  [1 3 5 7] - - - [5, 7, 2 3] - - - [6, 1 3 5] - - - [4, 6, 1 3] - - -
  velocity: 88 . . . 80 . . . 86 . . . 82 . . .
}

pattern string_bed {
  [1 5] - - - [5, 2] - - - [6, 3] - - - [4, 1] - - -
  velocity: 78 . . . 74 . . . 76 . . . 72 . . .
}

scene morning { drums = brush bass = root_line guitar = pluck keys = piano_pad strings = string_bed }
scene sunlight { drums = brush bass = root_line guitar = pluck keys = piano_pad strings = string_bed }

automate strings.cutoff {
  @1.1.1 1500Hz
  @9.1.1 3000Hz linear
  @16.4.4 1850Hz linear
}

song { morning*8 sunlight*8 }

master { insert = soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "funk-groove",
			Title:       "Funk Groove",
			Genre:       "Nu-Funk",
			BPM:         108,
			Key:         "E minor",
			Description: "Swung pocket drums with ghost snares, compressed slap-ready bass, and bright clav 7ths.",
			Tracks:      []string{"drums", "bass", "keys", "pad"},
		},
		Source: `cicada 2

title "Funk Groove"
tempo 108
key e minor

fx room reverb { size = 0.72 decay = 850ms damp = 5800Hz highpass = 240Hz predelay = 14ms mix = 1 }
fx hall reverb { size = 1.15 decay = 2.1s damp = 4800Hz highpass = 260Hz predelay = 24ms mix = 1 }
fx drum_snap transient { attack = 2.5dB sustain = -0.5dB fast = 1.5ms slow = 22ms release = 75ms }
fx bass_comp comp { threshold = -14dB ratio = 3 knee = 4dB attack = 8ms release = 90ms makeup = 3dB mix = 0.85 }
fx clav_hp eq { type = highpass frequency = 230Hz q = 0.707 }
fx pad_hp eq { type = highpass frequency = 260Hz q = 0.707 }
fx pad_sc comp { threshold = -16dB ratio = 3 knee = 4dB attack = 4ms release = 110ms makeup = 1dB mix = 0.7 sidechain = drums }
fx pad_wide width { amount = 1.3 bass_mono = 220Hz }
fx soft_clip drive { shape = soft gain = 1.8dB tone = 12000Hz mix = 0.45 }
fx glue comp { threshold = -15dB ratio = 2.2 knee = 6dB attack = 18ms release = 140ms makeup = 4dB mix = 0.65 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 110ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -10dB
  send room = -15dB
  bd_tune = 56Hz
  bd_decay = 185ms
  bd_click = 0.34
  sd_tune = 1.08
  sd_decay = 85ms
  sd_snappy = 140ms
  ch_tone = 7800Hz
  ch_decay = 28ms
  ch_level = -7dB
  oh_decay = 155ms
  oh_level = -9dB
}

track bass fm_bass {
  octave = 2
  voices = 2
  level = 0dB
  insert = bass_comp
  op3_level = 3.2
  op4_level = 1.6
  op4_decay = 280ms
  op1_decay = 900ms
  op1_release = 90ms
}

track keys clav {
  out = synth_bus
  octave = 3
  voices = 6
  level = 1dB
  pan = 0.14
  insert = clav_hp
  send room = -14dB
  pickup = both
  click = 0.42
  drive = 0.16
  gain = 1.2
}

track pad soft_pad {
  out = synth_bus
  octave = 4
  voices = 6
  level = -7dB
  pan = -0.14
  insert = pad_hp -> pad_sc -> pad_wide
  send hall = -11dB
  sub = 0
  cutoff = 1100Hz
  attack = 160ms
  release = 580ms
  chorus = 0.5
}

pattern pocket drums {
  swing = 57%
  bd: X..x6 .... x8... .x5.. | X..x6 .... x8... .x6..
  sd: .... X..x3 .x3.. X... | .... X..x3 .x3.. X..x3
  ch: x7x3x6x3 x7x3x6x4 x7x3x6x3 x7x3x5. | x7x3x6x3 x7x3x6x4 x7x3x6x3 x7x3x6.
  oh: .... .... .... ...x5 | .... .... .... ...x6
}

pattern bounce {
  swing = 57%
  1 . . 1 5, . 7, . 1 . . 3 4 . 5 .
  velocity: 118 . . 84 106 . 88 . 112 . . 82 94 . 98 .
}

pattern stabs {
  swing = 57%
  [1 3 5 7] . . . [1 3 5 7] . . [7, 2 4 6] - . . . [6, 1 3 5] . . .
  velocity: 112 . . . 86 . . 98 . . . . 96 . . .
}

pattern stabs_turn {
  swing = 57%
  [1 3 5 7] . . . [4, 6, 1 3] . . [5, 7, 2 4] - . . . [7, 2 4 6] . . .
  velocity: 112 . . . 94 . . 102 . . . . 88 . . .
}

pattern pad_chord {
  [1 3 5 7] - - - - - - - [6, 1 3 5] - - - - - - -
  velocity: 78 . . . . . . . 74 . . . . . . .
}

scene groove { drums = pocket bass = bounce keys = stabs pad = pad_chord }
scene turnaround { drums = pocket bass = bounce keys = stabs_turn pad = pad_chord }

automate pad.cutoff {
  @1.1.1 950Hz
  @9.1.1 2150Hz linear
  @16.4.4 1350Hz linear
}

song { groove*6 turnaround*2 groove*6 turnaround*2 }

master { insert = soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "cinematic-ambient",
			Title:       "Cinematic Ambient",
			Genre:       "Ambient Score",
			BPM:         72,
			Key:         "D minor",
			Description: "Wide blooming pads, warm resonant bass anchors, delicate felt-piano motifs, and airy master glue.",
			Tracks:      []string{"bass", "pad", "keys", "strings"},
		},
		Source: `cicada 2

title "Cinematic Ambient"
tempo 72
key d minor

fx room reverb { size = 1.15 decay = 2.4s damp = 5000Hz highpass = 240Hz predelay = 22ms mix = 1 }
fx hall reverb { size = 1.4 decay = 3.8s damp = 4600Hz highpass = 260Hz predelay = 34ms mix = 1 }
fx echo delay { time = 1/8. feedback = 0.34 damp = 3600Hz pingpong = true width = 1 highpass = 260Hz mix = 1 }
fx bass_lp eq { type = lowpass frequency = 1000Hz q = 0.707 }
fx pad_hp eq { type = highpass frequency = 320Hz q = 0.707 }
fx pad_wide width { amount = 1.5 bass_mono = 220Hz }
fx piano_hp eq { type = highpass frequency = 250Hz q = 0.707 }
fx strings_hp eq { type = highpass frequency = 300Hz q = 0.707 }
fx air eq { type = high_shelf frequency = 9kHz q = 0.707 gain = 1dB }
fx soft_clip drive { shape = soft gain = 1dB tone = 12000Hz mix = 0.35 }
fx glue comp { threshold = -16dB ratio = 1.6 knee = 6dB attack = 32ms release = 210ms makeup = 4dB mix = 0.55 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 150ms }

bus bass_bus {
  level = 0dB
  out = master
}

bus synth_bus {
  level = 0dB
  out = master
}

track bass fm_bass {
  out = bass_bus
  octave = 2
  voices = 2
  level = 0dB
  insert = bass_lp
  op3_level = 2.6
  op4_level = 0.9
  op1_decay = 2200ms
  op1_release = 260ms
}

track pad soft_pad {
  out = synth_bus
  octave = 4
  voices = 6
  level = -8dB
  pan = -0.14
  insert = pad_hp -> pad_wide
  send hall = -6dB
  sub = 0
  cutoff = 1100Hz
  attack = 450ms
  release = 1400ms
  chorus = 0.68
}

track keys piano {
  out = synth_bus
  octave = 4
  level = -3dB
  pan = 0.14
  insert = piano_hp
  send room = -6dB
  send echo = -11dB
}

track strings string_machine {
  out = synth_bus
  octave = 4
  voices = 6
  level = -9dB
  insert = strings_hp
  send hall = -7dB
  cutoff = 1600Hz
  attack = 320ms
  release = 1100ms
  ensemble = 0.6
}

pattern pedal {
  1 - - - - - - - 6, - - - - - - -
  velocity: 102 . . . . . . . 98 . . . . . . .
}

pattern horizon {
  [1 3 5 2'] - - - - - - - [6, 1 3 5] - - - - - - -
  velocity: 88 . . . . . . . 82 . . . . . . .
}

pattern motif {
  swing = 54%
  5 . 3 . 1 . 2 . 3 - . . 5 . 1' .
  velocity: 86 . 74 . 96 . 72 . 98 . . . 90 . 110 .
}

pattern swell_strings {
  [1 5] - - - - - - - [6, 3] - - - - - - -
  velocity: 78 . . . . . . . 74 . . . . . . .
}

scene drift { bass = pedal pad = horizon keys = motif strings = swell_strings }
scene bloom { bass = pedal pad = horizon keys = motif strings = swell_strings }

automate pad.cutoff {
  @1.1.1 720Hz
  @9.1.1 1800Hz linear
  @16.4.4 950Hz linear
}

automate strings.cutoff {
  @1.1.1 1250Hz
  @9.1.1 2900Hz linear
  @16.4.4 1600Hz linear
}

song { drift*8 bloom*8 }

master { insert = air -> soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "ukg",
			Title:       "Classic UK Garage",
			Genre:       "UK Garage",
			BPM:         132,
			Key:         "G minor",
			Description: "61% swung 2-step drums, M1 organ bass, soulful Rhodes chords, and deep sub glue.",
			Tracks:      []string{"drums", "bass", "organ", "keys", "pad"},
		},
		Source: `cicada 2

title "Classic UK Garage"
tempo 132
key g minor

fx room reverb { size = 0.72 decay = 780ms damp = 6200Hz highpass = 240Hz predelay = 14ms mix = 1 }
fx hall reverb { size = 1.18 decay = 2.2s damp = 5200Hz highpass = 260Hz predelay = 26ms mix = 1 }
fx echo delay { time = 1/8. feedback = 0.24 damp = 4200Hz pingpong = true width = 0.85 highpass = 260Hz mix = 1 }
fx drum_snap transient { attack = 2.5dB sustain = -0.5dB fast = 1.5ms slow = 20ms release = 70ms }
fx sub_lp eq { type = lowpass frequency = 540Hz q = 0.707 }
fx sub_sc comp { threshold = -18dB ratio = 3 knee = 4dB attack = 3ms release = 95ms makeup = 1dB mix = 0.65 sidechain = drums }
fx organ_hp eq { type = highpass frequency = 180Hz q = 0.707 }
fx organ_comp comp { threshold = -14dB ratio = 3 knee = 4dB attack = 6ms release = 95ms makeup = 2dB mix = 0.85 }
fx keys_hp eq { type = highpass frequency = 240Hz q = 0.707 }
fx pad_hp eq { type = highpass frequency = 260Hz q = 0.707 }
fx pad_sc comp { threshold = -17dB ratio = 3 knee = 4dB attack = 4ms release = 110ms makeup = 1dB mix = 0.7 sidechain = drums }
fx pad_wide width { amount = 1.35 bass_mono = 220Hz }
fx soft_clip drive { shape = soft gain = 1.8dB tone = 12000Hz mix = 0.45 }
fx glue comp { threshold = -15dB ratio = 2 knee = 6dB attack = 22ms release = 150ms makeup = 4dB mix = 0.62 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 120ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -11dB
  send room = -15dB
  bd_tune = 58Hz
  bd_decay = 175ms
  bd_sweep = 4.6
  bd_sweep_time = 24ms
  bd_click = 0.32
  bd_drive = 0.25
  sd_tune = 1.12
  sd_decay = 80ms
  sd_snappy = 125ms
  ch_tone = 8200Hz
  ch_decay = 24ms
  ch_metal = on
  ch_level = -7dB
  oh_tone = 8000Hz
  oh_decay = 155ms
  oh_metal = on
  oh_level = -9dB
  cp_tone = 1250Hz
  cp_decay = 95ms
  cp_level = -7dB
  rs_tune = 1.18
  rs_decay = 10ms
  rs_level = -7dB
}

track bass fm_bass {
  octave = 2
  voices = 2
  level = -1dB
  insert = sub_lp -> sub_sc
  op3_level = 1.5
  op4_level = 0.35
  op1_decay = 900ms
  op1_release = 90ms
}

track organ organ_jazz {
  out = synth_bus
  octave = 3
  voices = 4
  level = -3dB
  insert = organ_hp -> organ_comp
  drawbar1 = 8
  drawbar2 = 0
  drawbar3 = 8
  drawbar4 = 6
  drawbar5 = 0
  drawbar6 = 3
  drawbar7 = 0
  drawbar8 = 0
  drawbar9 = 0
  percussion = third
  percussion_fast = fast
  percussion_soft = normal
  scanner = off
  rotary_mix = 0.12
  click = 0.42
  drive = 0.14
}

track keys tine_ep {
  out = synth_bus
  octave = 4
  voices = 6
  level = -3dB
  pan = 0.12
  insert = keys_hp
  send room = -11dB
  send echo = -14dB
  hammer_felt = 0.65
  pickup_distance = 0.72
  release = 240ms
  drive = 0.1
  tremolo = 0.18
  tremolo_rate = 2.4Hz
  auto_pan = 0.24
}

track pad soft_pad {
  out = synth_bus
  octave = 4
  voices = 4
  level = -8dB
  pan = -0.14
  insert = pad_hp -> pad_sc -> pad_wide
  send hall = -10dB
  sub = 0
  cutoff = 980Hz
  attack = 180ms
  release = 620ms
  chorus = 0.52
}

pattern beat_2step drums {
  swing = 61%
  bd: X... ..x7. .... .... | X... ..x7. .... ..x4.
  sd: .... X... .x3.. X... | .... X... .x3.. X...
  cp: .... x8... .... x8... | .... x8... .... x8...
  rs: ..x5. .... .... ..x4. | ..x5. .... ..x4. ....
  ch: x7.x4. x8.x3. x7.x4. x8.x5. | x7.x4. x8.x3. x7.x4. x8.x5.
  oh: ..x5. .... ..x6. .... | ..x5. .... ..x6. ....
}

pattern beat_skip drums {
  swing = 61%
  bd: X... ..x7. .x4.. .... | X... ..x7. .x4.. ..x5.
  sd: .... X... .x3.. X..x3 | .... X... .x3.. X..x4
  cp: .... x8... .... x8... | .... x8... .... x8...
  rs: ..x5. .... ..x5. .... | ..x5. .... ..x5. ..x4.
  ch: x7.x4. x8.x3. x7.x4. x8.x5. | x7.x4. x8.x3. x7.x4. x8.x6.
  oh: ..x5. .... ..x6. .... | ..x5. .... ..x6. ....
}

pattern ukg_sub {
  swing = 61%
  1 - . . . . 1 . 6, - . . . . 5, .
  velocity: 112 . . . . . 86 . 108 . . . . . 94 .
}

pattern m1_organ {
  swing = 61%
  1 . . 1 . . 3 . 6, . . 6, . 5, . 7,
  velocity: 114 . . 88 . . 98 . 112 . . 88 . 98 . 90
}

pattern garage_chords {
  swing = 61%
  . . [1 3 5 7] . . [1 3 5 7] . . . . [6, 1 3 5] . . [5, 7, 2 4] . .
  velocity: 96 . 98 . . 74 . . . . 96 . . 84 . .
}

pattern ukg_pad {
  [1 3 5 7] - - - - - - - [6, 1 3 5] - - - [5, 7, 2 4] - - -
  velocity: 78 . . . . . . . 76 . . . 74 . . .
}

scene step { drums = beat_2step bass = ukg_sub organ = m1_organ keys = garage_chords pad = ukg_pad }
scene skip { drums = beat_skip bass = ukg_sub organ = m1_organ keys = garage_chords pad = ukg_pad }

automate pad.cutoff {
  @1.1.1 820Hz
  @9.1.1 1900Hz linear
  @16.4.4 1100Hz linear
}

song { step*8 skip*8 }

master { insert = soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "liquid-jungle",
			Title:       "Liquid Jungle",
			Genre:       "Jungle / DnB",
			BPM:         170,
			Key:         "F minor",
			Description: "170 BPM chopped breakbeat, booming FM sub, lush atmospheric pad, and shimmering glass keys.",
			Tracks:      []string{"drums", "bass", "keys", "pad"},
		},
		Source: `cicada 2

title "Liquid Jungle"
tempo 170
key f minor

fx room reverb { size = 0.78 decay = 820ms damp = 6200Hz highpass = 240Hz predelay = 14ms mix = 1 }
fx hall reverb { size = 1.28 decay = 2.9s damp = 4800Hz highpass = 280Hz predelay = 28ms mix = 1 }
fx echo delay { time = 1/8. feedback = 0.28 damp = 4200Hz pingpong = true width = 0.95 highpass = 260Hz mix = 1 }
fx drum_snap transient { attack = 3dB sustain = -0.5dB fast = 1.5ms slow = 18ms release = 65ms }
fx sub_lp eq { type = lowpass frequency = 440Hz q = 0.707 }
fx sub_sc comp { threshold = -18dB ratio = 3 knee = 4dB attack = 3ms release = 80ms makeup = 1dB mix = 0.65 sidechain = drums }
fx keys_hp eq { type = highpass frequency = 280Hz q = 0.707 }
fx pad_hp eq { type = highpass frequency = 250Hz q = 0.707 }
fx pad_sc comp { threshold = -16dB ratio = 3.2 knee = 4dB attack = 4ms release = 100ms makeup = 1dB mix = 0.72 sidechain = drums }
fx pad_wide width { amount = 1.4 bass_mono = 220Hz }
fx soft_clip drive { shape = soft gain = 2.2dB tone = 12500Hz mix = 0.5 }
fx glue comp { threshold = -15dB ratio = 2.2 knee = 6dB attack = 16ms release = 125ms makeup = 4dB mix = 0.65 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 100ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -11dB
  send room = -15dB
  bd_tune = 56Hz
  bd_decay = 165ms
  bd_sweep = 4.4
  bd_sweep_time = 20ms
  bd_click = 0.34
  bd_drive = 0.28
  sd_tune = 1.15
  sd_decay = 78ms
  sd_snappy = 140ms
  ch_tone = 8800Hz
  ch_decay = 22ms
  ch_metal = on
  ch_level = -6dB
  oh_tone = 8400Hz
  oh_decay = 155ms
  oh_metal = on
  oh_level = -9dB
  rs_tune = 1.2
  rs_level = -8dB
}

track bass fm_bass {
  octave = 2
  voices = 2
  level = 0dB
  insert = sub_lp -> sub_sc
  op3_level = 1.2
  op4_level = 0.25
  op1_decay = 1400ms
  op1_release = 130ms
}

track keys tine_bell {
  out = synth_bus
  octave = 4
  voices = 6
  level = -3dB
  pan = 0.14
  insert = keys_hp
  send room = -10dB
  send echo = -12dB
  pickup_position = 0.24
  hammer_felt = 0.45
  release = 340ms
}

track pad soft_pad {
  out = synth_bus
  octave = 4
  voices = 6
  level = -6dB
  pan = -0.14
  insert = pad_hp -> pad_sc -> pad_wide
  send hall = -8dB
  sub = 0
  cutoff = 1100Hz
  attack = 220ms
  release = 720ms
  chorus = 0.58
}

pattern break_intro drums {
  ch: x6x4x6x4 x7x4x6x4 x6x4x6x4 x7x4x6x5 | x6x4x6x4 x7x4x6x4 x6x4x6x4 x7x5x6x4
  rs: .... x5... ..x4. .... | .... x5... ..x4. ..x4.
  oh: .... .... .... ..x5. | .... .... .... ..x6.
}

pattern break_roll drums {
  bd: X... .... ..x6. ..x4. | X... .... x5.x6. ....
  sd: .... X..x3 .x3.. X..x3 | .... X..x3 ..x4. X..x4
  ch: x7x4x7x4 x8x4x7x4 x7x4x7x4 x8x5x7x4 | x7x4x7x4 x8x4x7x4 x7x4x7x4 x8x5x7x5
  oh: .... .... ..x5. .... | .... .... ..x5. ..x5.
}

pattern sub_line {
  1 - - - - - . 3 6, - - - - - 5, .
  velocity: 112 . . . . . . 92 108 . . . . . 96 .
}

pattern glass_keys {
  . 3 . 5 . 7 . 5 | . 1' . 7 . 5 . 3
  velocity: . 92 . 88 . 96 . 84 . 98 . 90 . 86 . 82
}

pattern liquid_pad {
  [1 3 5 7] - - - - - - - [6, 1 3 5] - - - [5, 7, 2 4] - - -
  velocity: 84 . . . . . . . 80 . . . 78 . . .
}

scene intro { drums = break_intro bass = sub_line keys = glass_keys pad = liquid_pad }
scene drop { drums = break_roll bass = sub_line keys = glass_keys pad = liquid_pad }

automate pad.cutoff {
  @1.1.1 760Hz
  @9.1.1 2200Hz linear
  @20.4.4 1250Hz linear
}

song { intro*4 drop*16 }

master { insert = soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "velvet-neosoul",
			Title:       "Velvet Neo-Soul",
			Genre:       "Neo-Soul / R&B",
			BPM:         86,
			Key:         "Eb minor",
			Description: "86 BPM swung pocket drums, lush Rhodes 9th/11th voicings, deep warm bass, and tape space.",
			Tracks:      []string{"drums", "bass", "keys", "pad"},
		},
		Source: `cicada 2

title "Velvet Neo-Soul"
tempo 86
key eb minor

fx room reverb { size = 0.88 decay = 1.35s damp = 4800Hz highpass = 220Hz predelay = 18ms mix = 1 }
fx hall reverb { size = 1.22 decay = 2.5s damp = 4200Hz highpass = 260Hz predelay = 28ms mix = 1 }
fx tape_echo tape { time = 1/8. feedback = 0.22 wow = 0.35 flutter = 0.18 saturation = 0.24 damp = 3400Hz highpass = 240Hz }
fx drum_snap transient { attack = 2dB sustain = -0.5dB fast = 2ms slow = 25ms release = 80ms }
fx bass_warm eq { type = lowpass frequency = 680Hz q = 0.707 }
fx keys_hp eq { type = highpass frequency = 190Hz q = 0.707 }
fx pad_hp eq { type = highpass frequency = 250Hz q = 0.707 }
fx pad_sc comp { threshold = -18dB ratio = 2.5 knee = 6dB attack = 6ms release = 140ms makeup = 1dB mix = 0.58 sidechain = drums }
fx pad_wide width { amount = 1.3 bass_mono = 220Hz }
fx soft_clip drive { shape = soft gain = 1.4dB tone = 11500Hz mix = 0.4 }
fx glue comp { threshold = -16dB ratio = 1.8 knee = 6dB attack = 26ms release = 185ms makeup = 3.5dB mix = 0.6 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 130ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -10dB
  send room = -13dB
  bd_tune = 48Hz
  bd_decay = 240ms
  bd_click = 0.16
  bd_drive = 0.2
  sd_tune = 0.94
  sd_tone = 0.7
  sd_decay = 115ms
  sd_snappy = 125ms
  ch_tone = 6200Hz
  ch_decay = 32ms
  ch_level = -8dB
  oh_tone = 6000Hz
  oh_decay = 165ms
  oh_level = -10dB
  rs_level = -7dB
}

track bass fm_bass {
  octave = 2
  voices = 2
  level = -2dB
  insert = bass_warm
  op3_level = 1.6
  op4_level = 0.45
  op1_decay = 1300ms
  op1_release = 150ms
}

track keys tine_ep {
  out = synth_bus
  octave = 4
  voices = 6
  level = -2dB
  pan = -0.08
  insert = keys_hp
  send room = -10dB
  send tape_echo = -15dB
  hammer_felt = 0.72
  pickup_distance = 0.8
  release = 340ms
  drive = 0.08
  tremolo = 0.16
  tremolo_rate = 1.5Hz
  auto_pan = 0.2
}

track pad soft_pad {
  out = synth_bus
  octave = 4
  voices = 6
  level = -7dB
  pan = 0.12
  insert = pad_hp -> pad_sc -> pad_wide
  send hall = -10dB
  sub = 0
  cutoff = 940Hz
  attack = 240ms
  release = 760ms
  chorus = 0.54
}

pattern pocket drums {
  swing = 60%
  bd: X... ..x6. .... .x5.. | X... ..x6. .x4.. .x5..
  sd: .... X..x3 .x3.. X... | .... X..x3 .x3.. X..x3
  ch: x6.x3. x7.x4. x6.x3. x7.x4. | x6.x3. x7.x4. x6.x3. x7.x5.
  rs: .... .... ..x4. .... | .... .... ..x4. ....
}

pattern neo_bass {
  swing = 60%
  1 - . . 1 . 3 . 6, - . . 5, . 7, .
  velocity: 110 . . . 86 . 90 . 106 . . . 94 . 88 .
}

pattern neo_chords {
  swing = 60%
  [1 3 7 2'] - - - . [6, 1 3 5] - - - - - [4, 6, 1 3] - - - .
  velocity: 94 . . . . 86 . . . . . 88 . . . .
}

pattern neo_turn {
  swing = 60%
  [6, 1 3 7] - - - . [4, 6, 1 5] - - - - - [5, 7, 2 6] - - - .
  velocity: 92 . . . . 88 . . . . . 90 . . . .
}

pattern velvet_pad {
  [1 3 5 7] - - - - - - - [6, 1 3 5] - - - - - - -
  velocity: 78 . . . . . . . 74 . . . . . . .
}

scene pocket { drums = pocket bass = neo_bass keys = neo_chords pad = velvet_pad }
scene bridge { drums = pocket bass = neo_bass keys = neo_turn pad = velvet_pad }

automate pad.cutoff {
  @1.1.1 700Hz
  @9.1.1 1420Hz linear
  @16.4.4 900Hz linear
}

song { pocket*8 bridge*8 }

master { insert = soft_clip -> glue -> ceiling }
`,
	},
	{
		createStarterMeta: createStarterMeta{
			ID:          "midnight-trap",
			Title:       "Midnight Trap",
			Genre:       "Trap / 808",
			BPM:         142,
			Key:         "C minor",
			Description: "142 BPM booming 808 sub, crisp hi-hat rolls, dark bell melody, and punchy bus glue.",
			Tracks:      []string{"drums", "bass", "keys", "pad"},
		},
		Source: `cicada 2

title "Midnight Trap"
tempo 142
key c minor

fx room reverb { size = 0.84 decay = 1.15s damp = 5400Hz highpass = 240Hz predelay = 16ms mix = 1 }
fx hall reverb { size = 1.3 decay = 2.8s damp = 4500Hz highpass = 280Hz predelay = 30ms mix = 1 }
fx echo delay { time = 1/8. feedback = 0.26 damp = 4000Hz pingpong = true width = 0.9 highpass = 260Hz mix = 1 }
fx drum_snap transient { attack = 3dB sustain = -0.8dB fast = 1.5ms slow = 20ms release = 70ms }
fx sub_drive drive { shape = soft gain = 5.5dB tone = 2400Hz mix = 0.55 }
fx sub_lp eq { type = lowpass frequency = 520Hz q = 0.707 }
fx sub_sc comp { threshold = -18dB ratio = 3.2 knee = 4dB attack = 3ms release = 90ms makeup = 1dB mix = 0.65 sidechain = drums }
fx keys_hp eq { type = highpass frequency = 260Hz q = 0.707 }
fx pad_hp eq { type = highpass frequency = 240Hz q = 0.707 }
fx pad_sc comp { threshold = -17dB ratio = 3 knee = 4dB attack = 4ms release = 110ms makeup = 1dB mix = 0.7 sidechain = drums }
fx pad_wide width { amount = 1.35 bass_mono = 220Hz }
fx soft_clip drive { shape = soft gain = 2.2dB tone = 12000Hz mix = 0.5 }
fx glue comp { threshold = -15dB ratio = 2.2 knee = 6dB attack = 18ms release = 135ms makeup = 4dB mix = 0.65 }
fx ceiling limiter { ceiling = -1dBTP lookahead = 4ms release = 110ms }

bus drum_bus {
  level = 0dB
  out = master
  insert = drum_snap
}

bus synth_bus {
  level = 0dB
  out = master
}

track drums drums {
  out = drum_bus
  level = -11dB
  send room = -15dB
  bd_tune = 50Hz
  bd_decay = 210ms
  bd_sweep = 4.2
  bd_sweep_time = 22ms
  bd_click = 0.36
  bd_drive = 0.3
  sd_tune = 1.05
  sd_decay = 95ms
  sd_snappy = 145ms
  ch_tone = 9200Hz
  ch_decay = 24ms
  ch_metal = on
  ch_level = -6dB
  oh_tone = 8600Hz
  oh_decay = 160ms
  oh_metal = on
  oh_level = -9dB
  cp_tone = 1300Hz
  cp_decay = 110ms
  cp_level = -7dB
}

track bass fm_bass {
  octave = 2
  voices = 2
  level = 0dB
  insert = sub_drive -> sub_lp -> sub_sc
  op3_level = 1.3
  op4_level = 0.3
  op1_decay = 1500ms
  op1_release = 160ms
}

track keys tine_bell {
  out = synth_bus
  octave = 4
  voices = 6
  level = -3dB
  pan = -0.12
  insert = keys_hp
  send room = -10dB
  send echo = -12dB
  pickup_position = 0.26
  hammer_felt = 0.5
  release = 320ms
}

track pad soft_pad {
  out = synth_bus
  octave = 4
  voices = 6
  level = -6dB
  pan = 0.14
  insert = pad_hp -> pad_sc -> pad_wide
  send hall = -8dB
  sub = 0
  cutoff = 920Hz
  attack = 220ms
  release = 720ms
  chorus = 0.55
}

pattern trap_verse drums {
  bd: X... ..x7. .... .... | X... ..x7. ..x5. ....
  sd: .... .... X... .... | .... .... X... ....
  cp: .... .... x7... .... | .... .... x7... ....
  ch: x7.x5. x7.x6. x7.x5. x7x5x6x4 | x7.x5. x7.x6. x7.x5. x6x5x7x5
}

pattern trap_hook drums {
  bd: X... ..x7. .... ..x6. | X... ..x7. ..x5. .x6..
  sd: .... .... X... .... | .... .... X... ....
  cp: .... .... x8... .... | .... .... x8... ....
  ch: x7x4x7x5 x7x5x7x5 x7.x5. x6x5x7x5 | x7x4x7x5 x7x5x7x5 x7.x5. x6x5x7x6
  oh: .... .... .... ..x5. | .... .... .... ..x5.
}

pattern sub_808 {
  1 - - - - - . 1 6, - - - . 5, - .
  velocity: 118 . . . . . . 94 114 . . . . 102 . .
}

pattern dark_bell {
  1 . 5 . 6 . 5 . 3 . 5 . 2 . 7, .
  velocity: 98 . 88 . 104 . 86 . 94 . 88 . 90 . 84 .
}

pattern dark_pad {
  [1 3 5] - - - - - - - [6, 1 3] - - - [5, 7, 2] - - -
  velocity: 82 . . . . . . . 78 . . . 76 . . .
}

scene verse { drums = trap_verse bass = sub_808 keys = dark_bell pad = dark_pad }
scene hook { drums = trap_hook bass = sub_808 keys = dark_bell pad = dark_pad }

automate pad.cutoff {
  @1.1.1 640Hz
  @9.1.1 1700Hz linear
  @16.4.4 980Hz linear
}

song { verse*8 hook*8 }

master { insert = soft_clip -> glue -> ceiling }
`,
	},
}

func findCreateStarter(id string) (createStarter, bool) {
	target := strings.ToLower(strings.TrimSpace(id))
	for _, s := range createStarters {
		if s.ID == target {
			return s, true
		}
	}
	return createStarter{}, false
}

func decodeCreateJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin edits are not allowed"})
		return false
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": "expected JSON"})
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "expected one JSON request"})
		return false
	}
	return true
}

func (s *studio) listCreateStarters(w http.ResponseWriter, r *http.Request) {
	metas := make([]createStarterMeta, len(createStarters))
	for i, starter := range createStarters {
		metas[i] = starter.createStarterMeta
	}
	w.Header().Set("Cache-Control", "no-store")
	studioJSON(w, http.StatusOK, map[string]any{
		"schema":   "cicada.create.starters.v1",
		"starters": metas,
	})
}

func (s *studio) applyCreateStarter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision,omitempty"`
		RequestID      string `json:"request_id,omitempty"`
		Generation     string `json:"generation,omitempty"`
		ID             string `json:"id"`
		DryRun         bool   `json:"dryRun"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	s.execCreateStarter(w, req.Revision, req.ID, req.DryRun, nil)
}

func mergeCreateResponse(res *edits.Result, fields, extra map[string]any) {
	resp := make(map[string]any, len(res.Response)+len(fields)+len(extra))
	for k, v := range res.Response {
		resp[k] = v
	}
	for k, v := range fields {
		resp[k] = v
	}
	for k, v := range extra {
		resp[k] = v
	}
	res.Response = resp
}

func (s *studio) execCreateStarter(w http.ResponseWriter, revision, id string, dryRun bool, extra map[string]any) {
	starter, ok := findCreateStarter(id)
	if !ok {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": fmt.Sprintf("unknown starter %q", id)})
		return
	}
	env := edits.Envelope{
		Version:  edits.EnvelopeVersion,
		Revision: revision,
		DryRun:   dryRun,
		Intents:  []edits.Intent{&edits.ReplaceText{Source: starter.Source}},
	}
	edit := studioEdit{Revision: revision, Label: "Load vibe: " + starter.Title}
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, nil, func(res *edits.Result) error {
		mergeCreateResponse(res, map[string]any{
			"starter": starter.createStarterMeta,
			"summary": "Loaded starter: " + starter.Title,
		}, extra)
		return nil
	}, nil)
}

func (s *studio) shapeTrackSound(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision,omitempty"`
		RequestID      string `json:"request_id,omitempty"`
		Generation     string `json:"generation,omitempty"`
		Track          string `json:"track"`
		Direction      string `json:"direction"`
		Strength       string `json:"strength"`
		DryRun         bool   `json:"dryRun"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	s.execCreateShape(w, req.Revision, req.Track, req.Direction, req.Strength, req.DryRun, nil)
}

func (s *studio) execCreateShape(w http.ResponseWriter, revision, track, direction, strength string, dryRun bool, extra map[string]any) {
	if strings.TrimSpace(track) == "" {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "choose a track to shape"})
		return
	}

	var plan controls.ShapePlan
	prepare := func(current []byte, opts *edits.Options) (edits.Envelope, error) {
		score, ds, err := opts.ParseProject(current, nil)
		if err != nil {
			return edits.Envelope{}, err
		}
		if score == nil || hasDiagnosticErrors(ds) {
			return edits.Envelope{}, fmt.Errorf("score must validate before shaping a track")
		}
		planned, err := controls.PlanTrackShape(score, track, direction, strength)
		if err != nil {
			return edits.Envelope{}, err
		}
		plan = planned
		intents := make([]edits.Intent, 0, len(plan.Changes))
		for _, ch := range plan.Changes {
			raw, err := json.Marshal(ch.After)
			if err != nil {
				return edits.Envelope{}, err
			}
			intents = append(intents, &edits.SetParam{
				Entity: edits.EntityID("param:" + ch.Path),
				Value:  json.RawMessage(raw),
			})
		}
		return edits.Envelope{
			Version:  edits.EnvelopeVersion,
			Revision: revision,
			DryRun:   dryRun,
			Intents:  intents,
		}, nil
	}

	edit := studioEdit{
		Revision: revision,
		Label:    fmt.Sprintf("Shape %s (%s)", track, strings.TrimSpace(direction)),
	}
	env := edits.Envelope{Version: edits.EnvelopeVersion, Revision: revision, DryRun: dryRun}
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, prepare, func(res *edits.Result) error {
		mergeCreateResponse(res, map[string]any{
			"shape":   plan,
			"summary": plan.Summary,
		}, extra)
		return nil
	}, nil)
}

func (s *studio) buildCreateProgression(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       string `json:"revision"`
		RequestID      string `json:"request_id,omitempty"`
		Generation     string `json:"generation,omitempty"`
		SourceRevision string `json:"source_revision"`
		Pattern        string `json:"pattern"`
		Key            string `json:"key"`
		Preset         string `json:"preset"`
		Octave         int    `json:"octave"`
		DryRun         bool   `json:"dryRun"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	sourceRev := strings.TrimSpace(req.SourceRevision)
	if sourceRev == "" {
		sourceRev = strings.TrimSpace(r.Header.Get("X-Cicada-Source-Revision"))
	}
	s.execCreateProgression(w, req.Revision, sourceRev, req.Pattern, req.Key, req.Preset, req.Octave, req.DryRun, nil)
}

func (s *studio) execCreateProgression(w http.ResponseWriter, revision, sourceRev, pattern, key, preset string, octaveReq int, dryRun bool, extra map[string]any) {
	presetName := strings.ToLower(strings.TrimSpace(preset))
	if presetName == "" {
		presetName = "dreamy"
	}

	var summary string
	prepare := func(current []byte, opts *edits.Options) (edits.Envelope, error) {
		score, ds, err := opts.ParseProject(current, nil)
		if err != nil {
			return edits.Envelope{}, err
		}
		if score == nil || hasDiagnosticErrors(ds) {
			return edits.Envelope{}, fmt.Errorf("score must validate before building a progression")
		}
		target := findNotesPattern(score, pattern)
		if target == nil {
			return edits.Envelope{}, fmt.Errorf("choose a notes pattern for the progression")
		}
		if len(target.Steps) < 4 {
			return edits.Envelope{}, fmt.Errorf("pattern %q needs at least 4 steps", target.Name)
		}

		rootName, scaleName, err := resolveProgressionKey(score, key)
		if err != nil {
			return edits.Envelope{}, err
		}
		octave := octaveReq
		if octave == 0 {
			octave = inferPatternOctave(score, target.Name)
		}
		if octave < 2 {
			octave = 2
		}
		if octave > 5 {
			octave = 5
		}

		voicings, label, err := diatonicProgression(rootName, scaleName, presetName, octave)
		if err != nil {
			return edits.Envelope{}, err
		}

		slots, hold := progressionSlots(len(target.Steps))
		if len(slots) == 0 {
			return edits.Envelope{}, fmt.Errorf("pattern %q length %d cannot hold a progression", target.Name, len(target.Steps))
		}
		intents := make([]edits.Intent, 0, len(slots))
		for i, stepIdx := range slots {
			notes := voicings[i%len(voicings)]
			intents = append(intents, &edits.SetChord{
				Entity: edits.EntityID(fmt.Sprintf("step:%s/%d", target.Name, stepIdx)),
				Notes:  notes,
				Hold:   hold,
			})
		}
		summary = fmt.Sprintf("Set %s on %s (%s %s: %s)", target.Name, rootName, scaleName, presetName, label)
		return edits.Envelope{
			Version:  edits.EnvelopeVersion,
			Revision: revision,
			DryRun:   dryRun,
			Intents:  intents,
		}, nil
	}

	edit := studioEdit{
		Revision:       revision,
		SourceRevision: sourceRev,
		Label:          "Build chord progression (" + presetName + ")",
	}
	env := edits.Envelope{
		Version:  edits.EnvelopeVersion,
		Revision: revision,
		DryRun:   dryRun,
		Intents:  []edits.Intent{&edits.SetChord{}},
	}
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, prepare, func(res *edits.Result) error {
		mergeCreateResponse(res, map[string]any{"summary": summary}, extra)
		return nil
	}, nil)
}

func (s *studio) polishMix(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision,omitempty"`
		RequestID      string `json:"request_id,omitempty"`
		Generation     string `json:"generation,omitempty"`
		DryRun         bool   `json:"dryRun"`
		ConfirmUpgrade bool   `json:"confirmUpgrade"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	s.execCreatePolish(w, req.Revision, req.DryRun, req.ConfirmUpgrade, nil)
}

func (s *studio) execCreatePolish(w http.ResponseWriter, revision string, dryRun, confirmUpgrade bool, extra map[string]any) {
	if studioRecoveryConflictErr := studioRecoveryConflict(s.path); studioRecoveryConflictErr != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": studioRecoveryConflictErr.Error()})
		return
	}

	s.mu.Lock()
	if s.captureID != "" {
		s.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]any{"error": errMixerDuringCapture.Error()})
		return
	}
	current, err := os.ReadFile(s.path)
	if err != nil {
		s.mu.Unlock()
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if studioRevision(current) != revision {
		playingRev := studioRevision(s.lastGoodSource)
		s.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]any{
			"error":           "score changed on disk; reload before saving",
			"revision":        studioRevision(current),
			"source":          string(current),
			"playingRevision": playingRev,
		})
		return
	}
	opts, err := s.editOptions(current, nil)
	s.mu.Unlock()
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}

	score, ds, err := opts.ParseProject(current, nil)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	if score == nil || hasDiagnosticErrors(ds) {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "score must validate before polishing the mix"})
		return
	}

	intents, findings, summary, err := planMixPolish(s.path, score, confirmUpgrade)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	if len(intents) == 0 {
		resp := map[string]any{
			"ok":              true,
			"written":         false,
			"unchanged":       true,
			"alreadyBalanced": true,
			"revision":        revision,
			"findings":        findings,
			"summary":         summary,
		}
		for k, v := range extra {
			resp[k] = v
		}
		studioJSON(w, http.StatusOK, resp)
		return
	}

	edit := studioEdit{Revision: revision, Label: "Fix my mix"}
	env := edits.Envelope{
		Version:  edits.EnvelopeVersion,
		Revision: revision,
		DryRun:   dryRun,
		Intents:  intents,
	}
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterMixer, nil, func(res *edits.Result) error {
		mergeCreateResponse(res, map[string]any{
			"findings": findings,
			"summary":  summary,
		}, extra)
		return nil
	}, nil)
}

const createPromptHelp = `Try: "make bass brighter", "dreamy chords", "load lo-fi vibe", or "fix my mix".`

func (s *studio) runCreatePrompt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision"`
		RequestID      string `json:"request_id,omitempty"`
		Generation     string `json:"generation,omitempty"`
		Prompt         string `json:"prompt"`
		Track          string `json:"track"`
		Pattern        string `json:"pattern"`
		DryRun         bool   `json:"dryRun"`
		ConfirmUpgrade bool   `json:"confirmUpgrade"`
	}
	if !decodeCreateJSON(w, r, &req) {
		return
	}
	if req.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	trimmed := strings.TrimSpace(req.Prompt)
	if trimmed == "" {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "Enter a prompt. " + createPromptHelp})
		return
	}
	sourceRev := strings.TrimSpace(req.SourceRevision)
	if sourceRev == "" {
		sourceRev = strings.TrimSpace(r.Header.Get("X-Cicada-Source-Revision"))
	}
	lower := strings.ToLower(trimmed)

	// 1. Mix polish keywords.
	for _, kw := range []string{"fix my mix", "fix mix", "polish", "master", "balance", "limiter", "clean up", "headroom"} {
		if strings.Contains(lower, kw) {
			s.execCreatePolish(w, req.Revision, req.DryRun, req.ConfirmUpgrade, map[string]any{"action": "polish"})
			return
		}
	}

	// 2. Explicit chord / progression request.
	if hasAnyPromptKeyword(lower, "chord", "progression", "voicing") {
		preset := promptProgressionPreset(lower)
		if preset == "" {
			preset = "dreamy"
		}
		s.execCreateProgression(w, req.Revision, sourceRev, req.Pattern, "", preset, 0, req.DryRun, map[string]any{"action": "progression", "preset": preset})
		return
	}

	// 3. Starter / vibe request.
	if starterID := matchPromptStarter(lower); starterID != "" {
		s.execCreateStarter(w, req.Revision, starterID, req.DryRun, map[string]any{"action": "starter"})
		return
	}

	// 4. Bare progression preset keyword.
	if preset := promptProgressionPreset(lower); preset != "" {
		s.execCreateProgression(w, req.Revision, sourceRev, req.Pattern, "", preset, 0, req.DryRun, map[string]any{"action": "progression", "preset": preset})
		return
	}

	// 5. Sound shaping request.
	if dir, ok := promptShapeDirection(lower); ok {
		strength := promptShapeStrength(lower)
		targetTrack, err := s.resolvePromptTrack(lower, req.Track)
		if err != nil {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		s.execCreateShape(w, req.Revision, targetTrack, dir, strength, req.DryRun, map[string]any{
			"action":    "shape",
			"track":     targetTrack,
			"direction": dir,
		})
		return
	}

	studioJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"error": "Could not match that request. " + createPromptHelp,
	})
}

func hasAnyPromptKeyword(lower string, keywords ...string) bool {
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func promptProgressionPreset(lower string) string {
	switch {
	case strings.Contains(lower, "driving"):
		return "driving"
	case strings.Contains(lower, "uplift") || strings.Contains(lower, "lift"):
		return "lift"
	case strings.Contains(lower, "tension") || strings.Contains(lower, "tense"):
		return "tension"
	case strings.Contains(lower, "dreamy"):
		return "dreamy"
	default:
		return ""
	}
}

func matchPromptStarter(lower string) string {
	for _, starter := range createStarters {
		if strings.Contains(lower, strings.ToLower(starter.ID)) || strings.Contains(lower, strings.ToLower(starter.Title)) {
			return starter.ID
		}
	}
	aliases := []struct {
		keyword string
		id      string
	}{
		{"midnight trap", "midnight-trap"},
		{"trap", "midnight-trap"},
		{"808", "midnight-trap"},
		{"hip-hop", "midnight-trap"},
		{"hip hop", "midnight-trap"},
		{"drill", "midnight-trap"},
		{"liquid jungle", "liquid-jungle"},
		{"jungle", "liquid-jungle"},
		{"dnb", "liquid-jungle"},
		{"drum and bass", "liquid-jungle"},
		{"drum & bass", "liquid-jungle"},
		{"breakbeat", "liquid-jungle"},
		{"velvet neo-soul", "velvet-neosoul"},
		{"velvet neosoul", "velvet-neosoul"},
		{"neosoul", "velvet-neosoul"},
		{"neo-soul", "velvet-neosoul"},
		{"neo soul", "velvet-neosoul"},
		{"r&b", "velvet-neosoul"},
		{"rnb", "velvet-neosoul"},
		{"jazz-hop", "velvet-neosoul"},
		{"jazz hop", "velvet-neosoul"},
		{"lo-fi", "midnight-lofi"},
		{"lofi", "midnight-lofi"},
		{"midnight", "midnight-lofi"},
		{"acid", "acid-warehouse"},
		{"techno", "acid-warehouse"},
		{"warehouse", "acid-warehouse"},
		{"synthpop", "dreamy-synthpop"},
		{"synth pop", "dreamy-synthpop"},
		{"acoustic", "warm-acoustic"},
		{"funk", "funk-groove"},
		{"ambient", "cinematic-ambient"},
		{"cinematic", "cinematic-ambient"},
		{"uk garage", "ukg"},
		{"ukg", "ukg"},
		{"garage", "ukg"},
		{"2-step", "ukg"},
		{"2 step", "ukg"},
		{"two-step", "ukg"},
	}
	for _, entry := range aliases {
		if strings.Contains(lower, entry.keyword) {
			return entry.id
		}
	}
	return ""
}

func promptShapeDirection(lower string) (string, bool) {
	rules := []struct {
		direction string
		keywords  []string
	}{
		{"brighter", []string{"brighter", "bright", "crisp", "airy"}},
		{"darker", []string{"darker", "dark", "warmer", "warm", "mellow"}},
		{"punchier", []string{"punchier", "punchy", "snappy"}},
		{"softer", []string{"softer", "soft", "gentle", "smooth"}},
		{"longer", []string{"longer", "sustain", "bigger"}},
		{"tighter", []string{"tighter", "tight", "short", "dry"}},
		{"louder", []string{"louder", "boost"}},
		{"quieter", []string{"quieter", "tuck"}},
	}
	for _, r := range rules {
		if hasAnyPromptKeyword(lower, r.keywords...) {
			return r.direction, true
		}
	}
	return "", false
}

func promptShapeStrength(lower string) string {
	switch {
	case hasAnyPromptKeyword(lower, "subtle", "slightly", "little"):
		return "subtle"
	case hasAnyPromptKeyword(lower, "strong", "much", "very"):
		return "strong"
	default:
		return "medium"
	}
}

func (s *studio) resolvePromptTrack(lower, fallback string) (string, error) {
	s.mu.Lock()
	current, err := os.ReadFile(s.path)
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	opts, err := s.editOptions(current, nil)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	score, ds, err := opts.ParseProject(current, nil)
	if err != nil {
		return "", err
	}
	if score == nil || hasDiagnosticErrors(ds) {
		return "", fmt.Errorf("score must validate before shaping a track")
	}

	bestBoundary, bestSubstring := "", ""
	for _, tr := range score.Tracks {
		name := strings.ToLower(tr.Name)
		if name == "" {
			continue
		}
		if hasWordToken(lower, name) && len(tr.Name) > len(bestBoundary) {
			bestBoundary = tr.Name
		} else if strings.Contains(lower, name) && len(tr.Name) > len(bestSubstring) {
			bestSubstring = tr.Name
		}
	}
	if bestBoundary != "" {
		return bestBoundary, nil
	}
	if bestSubstring != "" {
		return bestSubstring, nil
	}
	if strings.TrimSpace(fallback) != "" {
		return strings.TrimSpace(fallback), nil
	}
	if len(score.Tracks) > 0 {
		return score.Tracks[0].Name, nil
	}
	return "", fmt.Errorf("load a vibe or add a track before shaping sound")
}

func hasWordToken(text, word string) bool {
	for i := 0; i <= len(text)-len(word); i++ {
		if text[i:i+len(word)] != word {
			continue
		}
		beforeOK := i == 0 || !isIdentChar(text[i-1])
		afterEnd := i + len(word)
		afterOK := afterEnd == len(text) || !isIdentChar(text[afterEnd])
		if beforeOK && afterOK {
			return true
		}
	}
	return false
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func planMixPolish(path string, score *notation.Score, confirmUpgrade bool) ([]edits.Intent, []string, string, error) {
	totalBars := 0
	for _, entry := range score.Song {
		if entry.Bars > 0 {
			totalBars += entry.Bars
		} else {
			totalBars++
		}
	}
	bars := 0
	if totalBars > 8 {
		bars = 8
	}
	analysis, err := scoreaudition.Analyze(score, scoreaudition.Options{
		Bars:     bars,
		AssetDir: filepath.Dir(path),
		TempDir:  os.TempDir(),
		Peaks:    4,
		NoBands:  false,
	})
	if err != nil {
		return nil, nil, "", err
	}

	report := analysis.Report
	var intents []edits.Intent
	var findings []string
	adjustedTrack := map[string]bool{}
	usedNames := usedMixerNames(score)

	limiterName := firstMasterEffectByKind(score, "limiter")
	if limiterName == "" {
		limiterName = nextUniqueEffectName(usedNames, "ceiling")
		intents = append(intents, &edits.AddEffect{
			Name:           limiterName,
			EffectKind:     "limiter",
			InsertOn:       "master",
			Settings:       map[string]json.RawMessage{"ceiling": json.RawMessage(`"-1dBTP"`)},
			ConfirmUpgrade: confirmUpgrade,
		})
		findings = append(findings, fmt.Sprintf("Added master limiter %q at -1 dBTP to protect headroom.", limiterName))
	}

	if score.Version == 2 {
		if !hasMasterEffectKind(score, "drive") {
			driveName := nextUniqueEffectName(usedNames, "soft_clip")
			intents = append(intents, &edits.AddEffect{
				Name:       driveName,
				EffectKind: "drive",
				InsertOn:   "master",
				Before:     limiterName,
				Settings: map[string]json.RawMessage{
					"shape": json.RawMessage(`"soft"`),
					"gain":  json.RawMessage(`"2dB"`),
					"tone":  json.RawMessage(`"12000Hz"`),
					"mix":   json.RawMessage(`"0.45"`),
				},
				ConfirmUpgrade: confirmUpgrade,
			})
			findings = append(findings, fmt.Sprintf("Added master soft-clipper %q ahead of %s.", driveName, limiterName))
		}
		if !hasMasterEffectKind(score, "comp") {
			glueName := nextUniqueEffectName(usedNames, "glue")
			intents = append(intents, &edits.AddEffect{
				Name:       glueName,
				EffectKind: "comp",
				InsertOn:   "master",
				Before:     limiterName,
				Settings: map[string]json.RawMessage{
					"threshold": json.RawMessage(`"-16dB"`),
					"ratio":     json.RawMessage(`"2"`),
					"knee":      json.RawMessage(`"6dB"`),
					"attack":    json.RawMessage(`"20ms"`),
					"release":   json.RawMessage(`"160ms"`),
					"makeup":    json.RawMessage(`"2dB"`),
					"mix":       json.RawMessage(`"0.6"`),
				},
				ConfirmUpgrade: confirmUpgrade,
			})
			findings = append(findings, fmt.Sprintf("Added master bus glue %q ahead of %s.", glueName, limiterName))
		}
	}

	if len(report.Peaks) > 0 && report.Peaks[0].TruePeakDBTP > -0.8 {
		if delta, before, after, ok := masterLevelTrim(score, -2.0); ok {
			raw, _ := json.Marshal(after)
			intents = append(intents, &edits.SetParam{
				Entity:         "param:master.level",
				Value:          json.RawMessage(raw),
				ConfirmUpgrade: confirmUpgrade,
			})
			findings = append(findings, fmt.Sprintf("Trimmed master level (%s -> %s, %.1f dB) for cleaner peak headroom.", before, after, delta))
		}
	}

	hasMasked := false
	for _, tr := range report.Tracks {
		if tr.Silent {
			continue
		}
		if tr.Masked {
			hasMasked = true
			if score.Version == 2 && isNonBassMelodicTrack(score, tr.ID) && hasSubMudMasking(tr.MaskingBands) && trackCanInsertHighpass(score, tr.ID) {
				eqName := nextUniqueEffectName(usedNames, tr.ID+"_hp")
				intents = append(intents, &edits.AddEffect{
					Name:       eqName,
					EffectKind: "eq",
					InsertOn:   tr.ID,
					Settings: map[string]json.RawMessage{
						"type":      json.RawMessage(`"highpass"`),
						"frequency": json.RawMessage(`"180Hz"`),
						"q":         json.RawMessage(`"0.707"`),
					},
					ConfirmUpgrade: confirmUpgrade,
				})
				adjustedTrack[tr.ID] = true
				findings = append(findings, fmt.Sprintf("Added 180 Hz sub-mud highpass EQ %q on %s instead of boosting level.", eqName, tr.ID))
				continue
			}
		}
		var delta float64
		var reason string
		switch {
		case tr.Masked && tr.LevelVsLoudestDB < -18:
			delta = 3.0
			reason = "strongly masked in midrange"
		case tr.Masked:
			delta = 2.5
			reason = "masked by louder instruments"
		case tr.LevelVsLoudestDB < -16:
			delta = 2.5
			reason = fmt.Sprintf("sitting %.1f dB below the lead element", -tr.LevelVsLoudestDB)
		}
		if delta > 0 {
			before, after, ok := shiftTrackMixLevel(score, tr.ID, delta)
			if ok {
				raw, _ := json.Marshal(after)
				intents = append(intents, &edits.SetParam{
					Entity:         edits.EntityID("param:" + tr.ID + ".level"),
					Value:          json.RawMessage(raw),
					ConfirmUpgrade: confirmUpgrade,
				})
				adjustedTrack[tr.ID] = true
				findings = append(findings, fmt.Sprintf("Lifted %s (%s -> %s) because it was %s.", tr.ID, before, after, reason))
			}
		}
	}

	if hasMasked && len(report.Tracks) > 1 {
		for _, tr := range report.Tracks {
			if tr.Silent || adjustedTrack[tr.ID] {
				continue
			}
			if tr.EnergySharePct > 72 && tr.LevelVsLoudestDB >= -0.5 {
				before, after, ok := shiftTrackMixLevel(score, tr.ID, -2.0)
				if ok {
					raw, _ := json.Marshal(after)
					intents = append(intents, &edits.SetParam{
						Entity:         edits.EntityID("param:" + tr.ID + ".level"),
						Value:          json.RawMessage(raw),
						ConfirmUpgrade: confirmUpgrade,
					})
					findings = append(findings, fmt.Sprintf("Tucked %s (%s -> %s) to leave space for masked tracks.", tr.ID, before, after))
					break
				}
			}
		}
	}

	if len(intents) == 0 {
		findings = append(findings, "Master chain is active and all sounding tracks sit within a healthy dynamic window.")
		return nil, findings, "Mix is already balanced — no edits needed.", nil
	}
	return intents, findings, strings.Join(findings, " "), nil
}

func firstMasterEffectByKind(score *notation.Score, kind string) string {
	byName := map[string]string{}
	for _, fx := range score.Effects {
		byName[fx.Name] = fx.Kind
	}
	for _, p := range score.Master {
		if p.Name == "insert" {
			for _, field := range strings.Fields(strings.ReplaceAll(p.Value, "->", " ")) {
				if byName[field] == kind {
					return field
				}
			}
		}
	}
	return ""
}

func hasMasterEffectKind(score *notation.Score, kind string) bool {
	return firstMasterEffectByKind(score, kind) != ""
}

func hasMasterLimiter(score *notation.Score) bool {
	return hasMasterEffectKind(score, "limiter")
}

func usedMixerNames(score *notation.Score) map[string]bool {
	used := map[string]bool{}
	for _, fx := range score.Effects {
		used[fx.Name] = true
	}
	for _, tr := range score.Tracks {
		used[tr.Name] = true
	}
	for _, b := range score.Buses {
		used[b.Name] = true
	}
	return used
}

func nextUniqueEffectName(used map[string]bool, base string) string {
	if !used[base] {
		used[base] = true
		return base
	}
	for i := 2; i < 100; i++ {
		candidate := fmt.Sprintf("%s_%d", base, i)
		if !used[candidate] {
			used[candidate] = true
			return candidate
		}
	}
	candidate := base + "_fx"
	used[candidate] = true
	return candidate
}

func hasSubMudMasking(bands []string) bool {
	for _, b := range bands {
		if b == "sub" || b == "low" || b == "bass" {
			return true
		}
	}
	return false
}

func isNonBassMelodicTrack(score *notation.Score, trackID string) bool {
	lowerID := strings.ToLower(trackID)
	if strings.Contains(lowerID, "bass") || strings.Contains(lowerID, "sub") ||
		lowerID == "drums" || lowerID == "kick" || lowerID == "perc" {
		return false
	}
	kits := map[string]bool{}
	for _, k := range score.Kits {
		kits[k.Name] = true
	}
	for _, tr := range score.Tracks {
		if tr.Name != trackID {
			continue
		}
		if tr.Kind == "drums" || kits[tr.Kind] || tr.Kind == "fm_bass" || tr.Kind == "acid" || tr.Kind == "audio" {
			return false
		}
		return true
	}
	return false
}

func trackCanInsertHighpass(score *notation.Score, trackID string) bool {
	effects := map[string]notation.Effect{}
	for _, fx := range score.Effects {
		effects[fx.Name] = fx
	}
	for _, tr := range score.Tracks {
		if tr.Name != trackID {
			continue
		}
		var chain []string
		for _, p := range tr.Params {
			if p.Name == "insert" && p.Value != "" && p.Value != "none" {
				for _, field := range strings.Fields(strings.ReplaceAll(p.Value, "->", " ")) {
					chain = append(chain, field)
				}
			}
		}
		if len(chain) >= 8 {
			return false
		}
		for _, name := range chain {
			fx, ok := effects[name]
			if !ok || fx.Kind != "eq" {
				continue
			}
			for _, p := range fx.Params {
				if p.Name == "type" && p.Value == "highpass" {
					return false
				}
			}
		}
		return true
	}
	return false
}

func shiftTrackMixLevel(score *notation.Score, trackID string, deltaDB float64) (string, string, bool) {
	view, err := controls.ForTrack(score, trackID)
	if err != nil {
		return "", "", false
	}
	for _, tc := range view.Controls {
		if tc.Owner == "mix" && tc.Name == "level" {
			return shiftDBControl(tc, deltaDB)
		}
	}
	return "", "", false
}

func masterLevelTrim(score *notation.Score, deltaDB float64) (float64, string, string, bool) {
	var cur float64
	for _, p := range score.Master {
		if p.Name == "level" {
			s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(p.Value), "dB"))
			if v, err := strconv.ParseFloat(s, 64); err == nil {
				cur = v
			}
		}
	}
	for _, c := range controls.All().Of("master") {
		if c.Name != "level" || c.Min == nil || c.Max == nil {
			continue
		}
		if cur <= *c.Min+0.1 {
			return 0, "", "", false
		}
		next := math.Max(*c.Min, math.Min(*c.Max, cur+deltaDB))
		if math.Abs(next-cur) < 0.1 {
			return 0, "", "", false
		}
		return next - cur, formatCreateDB(cur), formatCreateDB(next), true
	}
	return 0, "", "", false
}

func shiftDBControl(tc controls.TrackControl, deltaDB float64) (string, string, bool) {
	if tc.Min == nil || tc.Max == nil {
		return "", "", false
	}
	cur := -6.0
	switch x := tc.Value.(type) {
	case float64:
		cur = x
	case int:
		cur = float64(x)
	}
	next := math.Max(*tc.Min, math.Min(*tc.Max, cur+deltaDB))
	before, after := formatCreateDB(cur), formatCreateDB(next)
	if before == after || math.Abs(next-cur) < 0.1 {
		return "", "", false
	}
	return before, after, true
}

func formatCreateDB(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	return s + "dB"
}

func findNotesPattern(score *notation.Score, name string) *notation.Pattern {
	want := strings.TrimSpace(name)
	for i := range score.Patterns {
		p := &score.Patterns[i]
		if p.Kind == "notes" && p.Performance == nil {
			if want == "" || p.Name == want {
				return p
			}
		}
	}
	return nil
}

func inferPatternOctave(score *notation.Score, pattern string) int {
	for _, scene := range score.Scenes {
		for _, b := range scene.Bindings {
			if b.Pattern != pattern {
				continue
			}
			for _, tr := range score.Tracks {
				if tr.Name == b.Track {
					for _, p := range tr.Params {
						if p.Name == "octave" {
							if n, err := strconv.Atoi(strings.TrimSpace(p.Value)); err == nil {
								return n
							}
						}
					}
				}
			}
		}
	}
	return 4
}

func resolveProgressionKey(score *notation.Score, requested string) (string, string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(requested))
	if trimmed == "" {
		root := strings.ToLower(strings.TrimSpace(score.KeyRoot))
		scale := strings.ToLower(strings.TrimSpace(score.Scale))
		if root == "" {
			root = "a"
		}
		if scale == "" {
			scale = "minor"
		}
		return root, scale, nil
	}
	fields := strings.Fields(trimmed)
	if len(fields) != 2 {
		return "", "", fmt.Errorf("key must name a root and scale, like \"a minor\"")
	}
	return fields[0], fields[1], nil
}

var createScaleIntervals = map[string][7]int{
	"major":    {0, 2, 4, 5, 7, 9, 11},
	"minor":    {0, 2, 3, 5, 7, 8, 10},
	"dorian":   {0, 2, 3, 5, 7, 9, 10},
	"phrygian": {0, 1, 3, 5, 7, 8, 10},
	"harmonic": {0, 2, 3, 5, 7, 8, 11},
	"mixo":     {0, 2, 4, 5, 7, 9, 10},
	"lydian":   {0, 2, 4, 6, 7, 9, 11},
	"locrian":  {0, 1, 3, 5, 6, 8, 10},
	"melodic":  {0, 2, 3, 5, 7, 9, 11},
}

func diatonicProgression(rootName, scaleName, preset string, octave int) ([][]int, string, error) {
	semi, ok := parseCreateRoot(rootName)
	if !ok {
		return nil, "", fmt.Errorf("unknown key root %q", rootName)
	}
	effectiveScale := scaleName
	if effectiveScale == "pent" || effectiveScale == "blues" {
		effectiveScale = "minor"
	}
	if effectiveScale == "majpent" {
		effectiveScale = "major"
	}
	intervals, ok := createScaleIntervals[effectiveScale]
	if !ok {
		return nil, "", fmt.Errorf("unknown scale %q", scaleName)
	}

	isMajorFeel := effectiveScale == "major" || effectiveScale == "mixo" || effectiveScale == "lydian"
	var degrees [4]int
	var roman string
	switch preset {
	case "dreamy":
		if isMajorFeel {
			degrees = [4]int{0, 5, 3, 4}
			roman = "I - vi - IV - V"
		} else {
			degrees = [4]int{0, 5, 2, 6}
			roman = "i - VI - III - VII"
		}
	case "driving":
		if isMajorFeel {
			degrees = [4]int{0, 4, 5, 3}
			roman = "I - V - vi - IV"
		} else {
			degrees = [4]int{0, 6, 5, 6}
			roman = "i - VII - VI - VII"
		}
	case "lift":
		if isMajorFeel {
			degrees = [4]int{3, 4, 0, 5}
			roman = "IV - V - I - vi"
		} else {
			degrees = [4]int{3, 5, 0, 4}
			roman = "iv - VI - i - v"
		}
	case "tension":
		if isMajorFeel {
			degrees = [4]int{1, 4, 2, 5}
			roman = "ii - V - iii - vi"
		} else {
			degrees = [4]int{0, 3, 4, 1}
			roman = "i - iv - v - ii"
		}
	default:
		return nil, "", fmt.Errorf("unknown progression preset %q", preset)
	}

	if effectiveScale == "lydian" || effectiveScale == "locrian" || effectiveScale == "melodic" {
		labels := make([]string, len(degrees))
		for i, d := range degrees {
			labels[i] = scaleDegreeLabel(intervals, d)
		}
		roman = strings.Join(labels, " - ")
	}

	baseMIDI := 12*(octave+1) + semi
	chords := make([][]int, 4)
	for i, d := range degrees {
		n0 := scalePitchMIDI(baseMIDI, intervals, d)
		n1 := scalePitchMIDI(baseMIDI, intervals, d+2)
		n2 := scalePitchMIDI(baseMIDI, intervals, d+4)
		chords[i] = []int{clampMIDI(n0), clampMIDI(n1), clampMIDI(n2)}
	}
	return chords, roman, nil
}

// scaleDegreeLabel names the triad on a degree of a seven-note scale: a roman
// numeral, lower case for a minor or diminished triad, with ° for diminished
// and + for augmented, and a b or # prefix when the degree's root differs from
// the major scale's.
func scaleDegreeLabel(intervals [7]int, degree int) string {
	major := createScaleIntervals["major"]
	third := (intervals[(degree+2)%7] - intervals[degree] + 12) % 12
	fifth := (intervals[(degree+4)%7] - intervals[degree] + 12) % 12
	numeral := [...]string{"I", "II", "III", "IV", "V", "VI", "VII"}[degree]
	prefix := ""
	switch intervals[degree] - major[degree] {
	case -1:
		prefix = "b"
	case 1:
		prefix = "#"
	}
	switch {
	case third == 3 && fifth == 6:
		return prefix + strings.ToLower(numeral) + "°"
	case third == 3:
		return prefix + strings.ToLower(numeral)
	case fifth == 8:
		return prefix + numeral + "+"
	}
	return prefix + numeral
}

func parseCreateRoot(root string) (int, bool) {
	base := map[byte]int{'c': 0, 'd': 2, 'e': 4, 'f': 5, 'g': 7, 'a': 9, 'b': 11}
	if len(root) == 0 || len(root) > 2 {
		return 0, false
	}
	n, ok := base[root[0]]
	if !ok {
		return 0, false
	}
	if len(root) == 2 {
		switch root[1] {
		case '#':
			n = (n + 1) % 12
		case 'b':
			n = (n + 11) % 12
		default:
			return 0, false
		}
	}
	return n, true
}

func scalePitchMIDI(base int, intervals [7]int, degree int) int {
	oct := degree / 7
	idx := degree % 7
	return base + oct*12 + intervals[idx]
}

func clampMIDI(note int) int {
	for note < 36 {
		note += 12
	}
	for note > 84 {
		note -= 12
	}
	return note
}

func progressionSlots(steps int) ([]int, int) {
	if steps >= 16 {
		hold := steps / 4
		return []int{0, hold, 2 * hold, 3 * hold}, hold
	}
	if steps >= 8 {
		return []int{0, 2, 4, 6}, 2
	}
	if steps >= 4 {
		return []int{0, 2}, 2
	}
	return nil, 0
}
