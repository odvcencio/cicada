//go:build !tinygo

package paramdefs

import "strings"

// Meaning says in one line what the control of a registry, HostOnly or
// SamplerSettings row does, for the control catalog (cicada params and cicada
// explain). It is host metadata: no WebAssembly build compiles this file. A
// test fails when a row has no meaning or a meaning names no row. The
// instrument.p slots carry an authored parameter and have none.
func Meaning(id string) string {
	if text, ok := meanings[id]; ok {
		return text
	}
	if lane, field, ok := drumRow(id); ok {
		if text, ok := drumFieldMeanings[lane+"."+field]; ok {
			return text
		}
		if text, ok := drumFieldMeanings[field]; ok {
			return strings.ReplaceAll(text, "LANE", drumLaneNames[lane])
		}
	}
	return ""
}

// drumRow splits drum.<lane>.<field>.
func drumRow(id string) (lane, field string, ok bool) {
	rest, found := strings.CutPrefix(id, "drum.")
	if !found {
		return "", "", false
	}
	lane, field, ok = strings.Cut(rest, ".")
	_, known := drumLaneNames[lane]
	return lane, field, ok && known
}

var drumLaneNames = map[string]string{
	"bd": "kick", "sd": "snare", "ch": "closed hi-hat", "oh": "open hi-hat", "cp": "clap",
	"rs": "rimshot", "lt": "low tom", "mt": "mid tom", "ht": "high tom", "cb": "cowbell", "cy": "cymbal",
}

// drumFieldMeanings hold a field's meaning for every lane (LANE is replaced by
// the lane's name) or, keyed lane.field, for one lane.
var drumFieldMeanings = map[string]string{
	"level":         "level of the LANE sound in the kit",
	"pan":           "stereo position of the LANE sound, from -1 (left) to 1 (right)",
	"tune":          "pitch of the LANE sound as a ratio of its built-in tuning; 1 is unchanged",
	"decay":         "how long the LANE sound rings",
	"bd.tune":       "pitch the kick settles to, in Hz",
	"bd.sweep":      "how far above its settled pitch the kick starts, as a multiple; higher values give a stronger pitch drop",
	"bd.sweep_time": "how fast the kick's pitch drop settles",
	"bd.click":      "level of the noise click at the kick's attack",
	"bd.drive":      "saturation of the kick body; higher values add harmonics",
	"sd.tone":       "pitch of the snare's tonal body as a ratio of its built-in tuning",
	"sd.mix":        "balance between the snare's tonal body (0) and its noise rattle (1)",
	"sd.snappy":     "how long the snare's noise rattle lasts",
	"ch.tone":       "center frequency of the closed hi-hat's metallic band",
	"ch.metal":      "on switches the closed hi-hat to a more metallic tone",
	"oh.tone":       "center frequency of the open hi-hat's metallic band",
	"oh.metal":      "on switches the open hi-hat to a more metallic tone",
	"cp.tone":       "center frequency of the clap's noise band",
	"cp.spread":     "time between the clap's individual hand hits",
	"lt.sweep":      "how far the low tom's pitch drops after the hit; 0 is a steady pitch",
	"mt.sweep":      "how far the mid tom's pitch drops after the hit; 0 is a steady pitch",
	"ht.sweep":      "how far the high tom's pitch drops after the hit; 0 is a steady pitch",
	"cy.tone":       "brightness of the cymbal's noise band as a ratio of its built-in tuning",
}

var meanings = map[string]string{
	"mix.gain":      "track output level (the fader); off silences the track",
	"mix.pan":       "stereo position of the track, from -1 (left) to 1 (right)",
	"mix.send_a":    "how much of the track goes to the delay return",
	"mix.send_b":    "how much of the track goes to the reverb return",
	"mix.trim":      "input level of the track before its inserts, -24 to +24 dB; it sets the level into a compressor, and the fader still sets the level out",
	"mix.polarity":  "polarity of the track before its inserts: normal, or invert to flip the waveform",
	"mix.stereo":    "how the track's two channels reach the mix: balance (the pan control), mono (fold both channels to one) or dual (place left and right separately with pan_left and pan_right)",
	"mix.pan_left":  "with stereo = dual, where the track's left channel sits, from -1 (left) to 1 (right)",
	"mix.pan_right": "with stereo = dual, where the track's right channel sits, from -1 (left) to 1 (right)",
	"mix.mute":      "silences the track while on",
	"mix.solo":      "while any track is soloed, only soloed tracks play",
	"mix.send_pre":  "takes the track's sends before its fader (on) or after it (off)",
	"mix.bus":       "the bus the track feeds: music or sfx",
	"mix.insert":    "the track's insert chain: effect names in signal order, or none",
	"mix.bus.level": "level of the bus", "mix.bus.pan": "stereo position of the bus",
	"mix.bus.mute": "silences the bus while on", "mix.bus.solo": "solos the bus while on",
	"mix.bus.insert":         "the bus insert chain: effect names in signal order, or none",
	"mix.bus.send.delay":     "how much of the bus goes to the delay return",
	"mix.bus.send.reverb":    "how much of the bus goes to the reverb return",
	"mix.bus.out":            "where the bus output goes",
	"mix.master.level":       "level of the master output",
	"mix.master.pan":         "stereo position of the master output",
	"mix.master.mute":        "silences the master output while on",
	"mix.master.solo":        "solos the master output while on",
	"mix.master.insert":      "the master insert chain: effect names in signal order, or none",
	"mix.master.send.delay":  "how much of the master goes to the delay return",
	"mix.master.send.reverb": "how much of the master goes to the reverb return",
	"mix.master.out":         "where the master output goes",
	"global.tempo":           "song tempo in beats per minute; a scene can change it at its start",
	"global.transpose":       "transposes every pitched track by this many semitones",

	"fx.drive.shape":     "saturation curve: soft, hard, fold or diode",
	"fx.drive.gain":      "gain into the saturator; more gain drives it harder for more distortion",
	"fx.drive.tone":      "cutoff of the low-pass filter after the saturator; lower values darken the distortion",
	"fx.drive.mix":       "balance between driven (1) and dry (0) signal",
	"fx.drive.mode":      "native drive mode: legacy, tape, console, tube or exciter (adds harmonics above 3 kHz)",
	"fx.drive.head_bump": "low-end 85 Hz tape head-bump warmth boost; native only",
	"fx.drive.bias":      "asymmetric even-harmonic bias color with DC blocking; native only",
	"fx.drive.air":       "high-frequency analog sheen and tape rolloff balance around 6.5 kHz; native only",

	"fx.delay.time":     "delay time in milliseconds, or a note division such as 1/8 or 3/16",
	"fx.delay.feedback": "how much of each echo feeds back into the delay; higher values give more repeats",
	"fx.delay.damp":     "cutoff of the low-pass filter in the feedback path; lower values darken each repeat",
	"fx.delay.highpass": "cutoff of the high-pass filter at the echo line's input; each repeat passes it once more and loses more low end; off by default",
	"fx.delay.pingpong": "on bounces the echoes between left and right",
	"fx.delay.width":    "stereo width of the echoes",
	"fx.delay.mix":      "level of the delay return's echoes",
	"fx.delay.mode":     "studio delay topology: legacy, tape, bbd, duck or shimmer; native only",
	"fx.delay.mod":      "stereo wow, flutter and chorus pitch modulation depth on the echoes; native only",
	"fx.delay.duck":     "dry-triggered dynamic ducking depth that lowers echoes while dry notes play; native only",
	"fx.delay.drive":    "warm analog saturation in the delay feedback loop; native only",

	"fx.reverb.size":       "scales the size of the simulated room",
	"fx.reverb.decay":      "length of the reverb tail",
	"fx.reverb.damp":       "cutoff of the high-frequency damping in the tail; lower values darken it",
	"fx.reverb.highpass":   "high-pass filter on the reverb input; higher values keep low end out of the tail",
	"fx.reverb.predelay":   "gap between the dry sound and the start of the reverb",
	"fx.reverb.mix":        "level of the reverb return's tail",
	"fx.reverb.mode":       "acoustic space profile: legacy, hall, plate, room, chamber or shimmer; native only",
	"fx.reverb.early":      "level of the 12-tap stereo early reflections blended ahead of the diffuse tail; native only",
	"fx.reverb.diffusion":  "density of the 8-stage stereo input diffusers; higher values smooth sharp transients; native only",
	"fx.reverb.mod":        "depth of independent modulation across all eight delay lines; native only",
	"fx.reverb.bass_decay": "low-band decay multiplier below 250 Hz relative to decay; native only",
	"fx.reverb.width":      "stereo width of the wet reverb signal, where 0 is mono and 2 is extra wide; native only",
	"fx.reverb.shimmer":    "amount of octave-up pitch-shifted energy fed back into the reverb tank; native only",

	"fx.comp.detect":      "level detector: peak or rms",
	"fx.comp.threshold":   "level above which the compressor reduces gain",
	"fx.comp.ratio":       "how strongly level above the threshold is reduced; 4 turns 4 dB over the threshold into 1 dB",
	"fx.comp.knee":        "width of the soft knee around the threshold",
	"fx.comp.attack":      "how quickly gain reduction starts when the level rises",
	"fx.comp.release":     "how quickly gain reduction recovers when the level falls",
	"fx.comp.makeup":      "gain added after compression, or auto",
	"fx.comp.mix":         "balance between compressed (1) and dry (0) signal, for parallel compression",
	"fx.comp.sidechain":   "the track or bus whose level drives the gain reduction instead of the compressor's own input",
	"fx.comp.character":   "analog compressor topology: clean, vca, opto or fet; native only",
	"fx.comp.sc_highpass": "2-pole Butterworth sidechain highpass cutoff in Hz (0 disables); keeps low bass from pumping the detector; native only",
	"fx.comp.warmth":      "level-compensated analog harmonic warmth on the compressed path; native only",

	"fx.eq.type":         "filter shape: peak, low_shelf, high_shelf, highpass or lowpass",
	"fx.eq.frequency":    "center or corner frequency of the filter",
	"fx.eq.q":            "bandwidth of a peak or the steepness of a shelf or pass filter; higher values are narrower",
	"fx.eq.gain":         "boost (positive) or cut (negative) of a peak or shelf",
	"fx.eq.dyn_thresh":   "level above which dynamic EQ modulation engages",
	"fx.eq.dyn_range":    "maximum dynamic gain shift applied when level exceeds dyn_thresh; negative cuts, positive boosts",
	"fx.eq.sidechain":    "track whose level drives dynamic EQ bands instead of the EQ's own input",
	"fx.eq.dyn_attack":   "time constant of a dynamic EQ's detector when the key rises, for every band of the effect",
	"fx.eq.dyn_release":  "time constant of a dynamic EQ's detector when the key falls, for every band of the effect: the envelope falls to 1/e of its value in this time",
	"fx.eq.key_highpass": "high-pass filter on the key that a dynamic EQ takes from another track, or off; second order, 12 dB per octave; the audio is not filtered",
	"fx.eq.channel":      "the signal the EQ filters: stereo (left and right), mid (their sum) or side (their difference); the other one passes through unchanged",
	"fx.eq.character":    "analog mastering or console EQ character: clean, pultec, neve, ssl or air; native only",
	"fx.eq.air":          "broad high-frequency air band sheen above 14 kHz; native only",
	"fx.eq.punch":        "Pultec-style 75 Hz low-end bloom paired with a 220 Hz mud carve; native only",
	"fx.eq.warmth":       "band-limited DC-blocked 2nd-harmonic analog transformer warmth; native only",

	"fx.ampcab.model":    "studio guitar or bass amp and cabinet voicing: legacy, twin, tweed, british, modern or svt; native only",
	"fx.ampcab.presence": "power-amp negative-feedback presence shimmer around 3 to 5 kHz; native only",
	"fx.ampcab.spring":   "mechanical spring tank reverb blend after the amplifier; native only",
	"fx.ampcab.mic":      "cabinet microphone placement from bright on-axis center (0) to warm off-axis edge (1); native only",

	"fx.deesser.frequency": "frequency above which sibilance is detected and reduced",
	"fx.deesser.threshold": "sibilance level above which the de-esser reduces gain",
	"fx.deesser.ratio":     "how strongly sibilance above the threshold is reduced",
	"fx.deesser.range":     "the most gain reduction the de-esser applies",
	"fx.deesser.attack":    "how quickly reduction starts on a sibilant",
	"fx.deesser.release":   "how quickly reduction recovers after a sibilant",
	"fx.deesser.mix":       "balance between processed (1) and dry (0) signal",

	"fx.chorus.voices":   "number of delayed copies the chorus mixes in, 1 to 3",
	"fx.chorus.rate":     "speed of the chorus modulation",
	"fx.chorus.depth":    "how far the chorus delay times swing",
	"fx.chorus.spread":   "stereo spread of the chorus copies",
	"fx.chorus.mix":      "balance between chorused (1) and dry (0) signal",
	"fx.chorus.mode":     "analog modulation topology: legacy, juno, dimension, ensemble or flanger; native only",
	"fx.chorus.warmth":   "BBD analog warmth and gentle high-frequency smoothing; native only",
	"fx.chorus.feedback": "bounded comb-filter feedback regeneration; native only",

	"fx.tape.time":       "echo time of the tape delay return, in milliseconds or as a note division",
	"fx.tape.feedback":   "how much of each echo feeds back; higher values give more repeats",
	"fx.tape.wow":        "depth of slow tape speed variation, which bends the echoes' pitch",
	"fx.tape.flutter":    "depth of fast tape speed variation",
	"fx.tape.saturation": "tape saturation of the echoes; higher values add harmonics",
	"fx.tape.damp":       "cutoff of the low-pass filter on the echoes; lower values darken each repeat",
	"fx.tape.highpass":   "cutoff of the high-pass filter at the echo line's input; each repeat passes it once more and loses more low end; off by default",

	"fx.transient.attack":    "boost (positive) or cut (negative) of note attacks",
	"fx.transient.sustain":   "boost (positive) or cut (negative) of the body after each attack",
	"fx.transient.fast":      "time constant of the fast envelope follower that finds attacks",
	"fx.transient.slow":      "time constant of the slow envelope follower that the fast one is compared with",
	"fx.transient.release":   "how quickly the shaper's gain returns to neutral",
	"fx.width.amount":        "stereo width: 0 is mono, 1 is unchanged and 2 doubles the side signal",
	"fx.width.bass_mono":     "frequency below which the master is made mono; 0 bypasses it",
	"fx.width.mono_guard":    "reduce the sides when estimated mono loss exceeds this level, up to 6 dB of reduction. Set 0 to bypass",
	"fx.master.eq.frequency": "center or corner frequency of a master EQ filter",
	"fx.limiter.ceiling":     "highest true-peak level the limiter lets through",
	"fx.limiter.lookahead":   "how far ahead the limiter looks to catch peaks",
	"fx.limiter.release":     "how quickly the limiter's gain reduction recovers",

	"acid.tune":    "coarse pitch offset in semitones",
	"acid.fine":    "fine pitch offset in cents",
	"acid.wave":    "oscillator shape, a crossfade from saw (0) to square (1)",
	"acid.pw":      "pulse width of the square wave; 0.5 is square",
	"acid.detune":  "pitch offset of a second oscillator in cents; 0 turns it off",
	"acid.sub":     "level of a square sub oscillator one octave down",
	"acid.cutoff":  "resting cutoff frequency of the filter, before the envelope opens it",
	"acid.reso":    "filter resonance; high values give the squelch and self-oscillation",
	"acid.envmod":  "how far the filter envelope opens the cutoff on each note",
	"acid.decay":   "how long the filter envelope takes to close after each note starts",
	"acid.accent":  "how much accented steps raise the level and open the filter",
	"acid.drive":   "saturation after the filter; higher values add harmonics",
	"acid.release": "how long a note takes to stop after its gate ends",
	"acid.slide":   "glide time between slid notes",
	"acid.gate":    "default note length as a percentage of the step",
	"acid.filter":  "filter model: diode or ladder",
	"acid.savage":  "on blends in an aggressive saturation stage and raises the filter's resonance feedback by a quarter",
	"acid.octave":  "octave the pattern's note numbers play in",

	"piano.sustain":    "damper pedal, continuous: 0 lets released notes be damped, 1 lifts the dampers fully, and values between damp them partly",
	"piano.voicing":    "acoustic piano voicing: legacy, concert, felt, bright or upright; native only",
	"piano.brightness": "hammer contact and soundboard brightness of the studio piano; native only",
	"piano.felt":       "felt softness and intimate keybed/damper cue balance of the studio piano; native only",
	"piano.body":       "spruce soundboard cabinet and sympathetic harp resonance level; native only",
	"piano.width":      "stereo width across the piano keyboard; native only",
	"piano.voices":     "maximum simultaneous struck keys of the studio piano, 8 to 24; native only",

	"drum.kit":       "studio drum kit profile: legacy, studio, vintage, rock, tight, jazz, trap, club, lofi or cinematic; native only",
	"drum.room":      "stereo overhead and wooden room microphone send level; native only",
	"drum.punch":     "parallel transient lift and soft console warmth on the studio drum bus; native only",
	"drum.width":     "drummer-perspective stereo spread of hats, toms, ride and crash; native only",
	"drum.tightness": "decay tightness across shells, snare wires and cymbals; native only",
	"drum.tone":      "overhead high-shelf brightness tilt of the studio drum kit; native only",

	"bowed.section":  "bowed string section: violin, viola, cello or contrabass; native only",
	"bowed.desks":    "number of players (desks) in the string section, 1 to 8; native only",
	"bowed.dynamic":  "base musical dynamic of the string section: p, mf, f or ff; native only",
	"bowed.spread":   "stereo seating width across the string section; native only",
	"bowed.cohesion": "shared bow-pressure correlation across desks; native only",

	"brass.section":  "brass ensemble section: trumpet, mellophone, trombone, sousaphone, french_horn or tuba; native only",
	"brass.desks":    "number of players (desks) in the brass section, 1 to 8; native only",
	"brass.dynamic":  "base musical dynamic of the brass section: p, mf, f or ff; native only",
	"brass.spread":   "stereo seating width across the brass section; native only",
	"brass.cohesion": "shared breath-pressure correlation across desks; native only",

	"bass.model":      "studio bass instrument model: pbass, jbass, upright, fretless or pick_bass; native only",
	"bass.tone":       "pickup and wood tone brightness of the studio bass; native only",
	"bass.body":       "cabinet and acoustic body resonance presence of the studio bass; native only",
	"bass.pluck":      "pluck position from warm neck (0) to tight bridge (1); native only",
	"bass.damping":    "string and palm damping shortening sustain and upper harmonics; native only",
	"bass.fret_noise": "level of tactile fingerboard, fret click and release cues; native only",
	"bass.width":      "stereo mic width above 140 Hz (sub-140 Hz stays mono-coherent); native only",
	"bass.glide":      "pitch glide time between legato and slid bass notes; native only",

	"pluck.model":      "studio guitar model: steel, nylon, clean, jazz or muted; native only",
	"pluck.tone":       "string and pickup tone brightness of the studio guitar; native only",
	"pluck.body":       "acoustic wood body or hollowbody resonance presence; native only",
	"pluck.pluck":      "pick or finger pluck position from warm neck (0) to crisp bridge (1); native only",
	"pluck.damping":    "palm-mute and string damping shortening note decay; native only",
	"pluck.fret_noise": "level of pick attack, fret slide and release cues; native only",
	"pluck.width":      "stereo microphone width across the guitar image; native only",
	"pluck.glide":      "pitch glide time between slid guitar notes; native only",

	"choir.section": "vocal ensemble section voicing: mixed, soprano, alto, tenor, bass or air; native only",
	"choir.vowel":   "vocal tract vowel shape: aah, ooh, mmm, eeh or swell (ooh to aah); native only",
	"choir.desks":   "number of singers (desks) per note, 1 to 8; native only",
	"choir.breath":  "aspirated breath and vocal air halo amount; native only",
	"choir.vibrato": "staggered human vibrato depth across singers; native only",
	"choir.warmth":  "chest warmth and upper-formant softness; native only",
	"choir.spread":  "stereo seating spread across the choir section; native only",
	"choir.attack":  "vocal onset attack time in milliseconds; native only",
	"choir.release": "vocal tail release time in milliseconds; native only",

	"wind.model":      "solo woodwind model: flute, clarinet, oboe, alto_sax or tenor_sax; native only",
	"wind.breath":     "breath halo, attack chiff and subtone air amount; native only",
	"wind.vibrato":    "delayed singing vibrato depth; native only",
	"wind.brightness": "embouchure and reed spectral brilliance; native only",
	"wind.glide":      "legato pitch glide time on slid notes; native only",
	"wind.spread":     "stereo studio room microphone width; native only",

	"orch.model": "orchestral tuned percussion or harp model: harp, celesta, timpani, kalimba or glockenspiel; native only",
	"orch.tone":  "mallet hardness and harmonic brightness of the orchestral percussion voice; native only",
	"orch.body":  "soundboard, kettle or wooden resonator box body level; native only",
	"orch.decay": "sustain tail length of the orchestral percussion voice; native only",
	"orch.width": "natural stereo register and room width; native only",

	"handperc.kit":       "studio acoustic hand percussion kit: studio, latin, acoustic or cinematic; native only",
	"handperc.room":      "studio wood room early reflections and short ambience level; native only",
	"handperc.tightness": "decay tightness across shells, shakers, tambourine and bells; native only",
	"handperc.tone":      "high-shelf brightness tilt across the hand percussion kit; native only",
	"handperc.width":     "stereo stage placement and room spread; native only",

	"analog.model":   "studio analog synthesizer or classic electric keys model: prophet, juno, moog, rhodes, wurli or b3; native only",
	"analog.tone":    "filter cutoff or tine/reed/drawbar tonal brightness; native only",
	"analog.res":     "analog ladder/SVF filter resonance or reed bite; native only",
	"analog.warmth":  "analog drift, transformer saturation and preamp bark; native only",
	"analog.chorus":  "built-in stereo BBD chorus, vibrato/tremolo or Leslie rotary speed/depth; native only",
	"analog.attack":  "amplitude and filter envelope attack time in milliseconds; native only",
	"analog.release": "amplitude and filter envelope release time in milliseconds; native only",
	"analog.width":   "stereo voice spread and chorus/rotary width; native only",
	"analog.glide":   "legato portamento pitch glide time in milliseconds; native only",

	"solo.model":      "expressive solo bowed or world plucked instrument model: violin, cello, erhu, mandolin, koto, oud or sitar; native only",
	"solo.tone":       "bow brilliance or plucked string brightness of the solo instrument; native only",
	"solo.body":       "wooden, snakeskin or gourd acoustic body resonance level; native only",
	"solo.vibrato":    "delayed lyrical vibrato depth of the solo instrument; native only",
	"solo.expression": "bow rosin bite or jawari/pick articulation strength; native only",
	"solo.width":      "intimate chamber stereo room microphone width; native only",
	"solo.pitch_bend": "pitch offset in semitones added to the played bend, clamped to two octaves either way (native only)",
	"solo.glide":      "smooth legato portamento or meend pitch slide time in milliseconds; native only",

	"guitar.bend":         "pitch bend in semitones",
	"guitar.vibrato":      "vibrato depth in cents",
	"guitar.brightness":   "pluck brightness; higher values keep more upper harmonics",
	"guitar.damping":      "palm-mute damping of the strings; higher values shorten notes",
	"guitar.pickup":       "pickup position along the string, as a fraction of its length",
	"guitar.drive":        "amp drive of the guitar; higher values add distortion",
	"guitar.experimental": "must be on: the guitar voice is experimental and asks for this opt-in",
	"guitar.octave":       "octave the pattern's note numbers play in",

	"keys.ep.tremolo":        "depth of the electric piano's tremolo; 0 is off",
	"keys.ep.tremolo_rate":   "speed of the tremolo and auto-pan",
	"keys.ep.auto_pan":       "depth of the stereo auto-pan that moves with the tremolo",
	"keys.ep.gain":           "output level of the electric piano as a linear multiplier",
	"keys.ep.drive":          "preamp saturation of the electric piano",
	"keys.clav.gain":         "output level of the clavinet as a linear multiplier",
	"keys.clav.drive":        "preamp saturation of the clavinet",
	"keys.organ.gain":        "output level of the organ as a linear multiplier",
	"keys.organ.drive":       "preamp saturation of the organ",
	"keys.organ.rotary_mix":  "how much of the organ passes through the rotary speaker",
	"keys.organ.rotary_fast": "rotary speaker speed: slow or fast",
	"keys.fm.gain":           "output level of the FM patch as a linear multiplier",
	"keys.fm.op1_level":      "output or modulation level of FM operator 1",
	"keys.fm.op2_level":      "output or modulation level of FM operator 2",
	"keys.fm.op3_level":      "output or modulation level of FM operator 3",
	"keys.fm.op4_level":      "output or modulation level of FM operator 4",
	"keys.fm.op5_level":      "output or modulation level of FM operator 5",
	"keys.fm.op6_level":      "output or modulation level of FM operator 6",
	"keys.analog.cutoff":     "filter cutoff frequency of the analog keys",
	"keys.analog.resonance":  "filter resonance of the analog keys",
	"keys.analog.drive":      "filter saturation of the analog keys",
	"keys.analog.output":     "output level of the analog keys",
	"keys.strings.cutoff":    "lowpass filter cutoff frequency of the string machine",
	"keys.strings.output":    "output level of the string machine",

	"track.eq.frequency": "center or cutoff frequency of the track's EQ insert; needs exactly one EQ insert on the track",
	"track.eq.q":         "resonance or bandwidth Q of the track's EQ insert; needs exactly one EQ insert on the track",
	"track.eq.gain":      "boost or cut in dB of the track's EQ insert; needs exactly one EQ insert on the track",
	"track.drive.gain":   "input gain into the track's drive insert; needs exactly one drive insert on the track",
	"track.drive.tone":   "lowpass tone cutoff of the track's drive insert; needs exactly one drive insert on the track",
	"track.drive.mix":    "dry and wet balance of the track's drive insert; needs exactly one drive insert on the track",

	"track.comp.threshold": "level in dB above which the track's compressor insert reduces gain; needs exactly one compressor insert on the track",
	"track.comp.ratio":     "compression ratio of the track's compressor insert; needs exactly one compressor insert on the track",
	"track.comp.attack":    "attack time in ms of the track's compressor insert; needs exactly one compressor insert on the track",
	"track.comp.release":   "release time in ms of the track's compressor insert; needs exactly one compressor insert on the track",
	"track.comp.gain":      "makeup gain in dB of the track's compressor insert (the effect's makeup setting); needs exactly one compressor insert on the track",

	"amp.drive":  "drive of the track's amp insert; needs exactly one amp insert on the track",
	"amp.tone":   "tone control of the track's amp insert; needs exactly one amp insert on the track",
	"amp.output": "output level of the track's amp insert; needs exactly one amp insert on the track",

	"chorus.rate":   "speed of the track's chorus insert; needs exactly one chorus insert on the track",
	"chorus.depth":  "depth of the track's chorus insert; needs exactly one chorus insert on the track",
	"chorus.spread": "stereo spread of the track's chorus insert; needs exactly one chorus insert on the track",
	"chorus.mix":    "dry and wet balance of the track's chorus insert; needs exactly one chorus insert on the track",

	"sampler.mode":   "oneshot plays each sample to its end; loop repeats it while the note is held",
	"sampler.voices": "how many notes the sampler can play at once",
	"sampler.root":   "the pitch the sample was recorded at, so other notes are transposed from it",

	"fx.multiband.low_xover":   "crossover frequency between the low and mid bands",
	"fx.multiband.high_xover":  "crossover frequency between the mid and high bands",
	"fx.multiband.low_thresh":  "compression threshold of the low band",
	"fx.multiband.mid_thresh":  "compression threshold of the mid band",
	"fx.multiband.high_thresh": "compression threshold of the high band",
	"fx.multiband.ratio":       "compression ratio of the three bands",
	"fx.multiband.upward":      "amount of upward OTT boost applied below each band's threshold",
	"fx.multiband.low_gain":    "makeup gain of the low band",
	"fx.multiband.mid_gain":    "makeup gain of the mid band",
	"fx.multiband.high_gain":   "makeup gain of the high band",
	"fx.multiband.attack":      "envelope attack time of the multiband compressor",
	"fx.multiband.release":     "envelope release time of the multiband compressor",
	"fx.multiband.mix":         "dry and wet balance of the multiband compressor",

	"fx.phaser.rate":     "LFO sweep rate of the stereo phaser",
	"fx.phaser.depth":    "sweep depth of the phaser notches",
	"fx.phaser.center":   "center frequency of the phaser all-pass stages",
	"fx.phaser.feedback": "resonance feedback amount of the phaser",
	"fx.phaser.stages":   "number of all-pass filter stages (4, 6, or 8)",
	"fx.phaser.stereo":   "stereo phase offset between the left and right LFOs",
	"fx.phaser.mix":      "dry and wet balance of the phaser",
	"fx.phaser.mode":     "studio analog phaser topology: legacy, vintage4, studio8 or biphase; native only",
	"fx.phaser.warmth":   "analog optical/JFET preamp saturation warmth on the studio phaser; native only",

	"fx.limiter.mode": "studio mastering limiter character: legacy, transparent, punch or analog; native only",
	"fx.limiter.clip": "pre-limiter soft-clipper density blending peak control before the brickwall stage; native only",
	"fx.limiter.link": "stereo detector linking from dual-mono (0) to fully stereo-linked (1); native only",

	"wavetable.table":          "2D wavetable bank preset: basic, reese, formant, bell, vocal, analog, pwm, acid, fm_bass, pluck, organ or pad",
	"wavetable.morph":          "continuous morph position across the wavetable frames",
	"wavetable.unison":         "number of unison oscillators per voice, from 1 to 7",
	"wavetable.detune":         "stereo detune spread across unison oscillators",
	"wavetable.cutoff":         "filter cutoff frequency of the wavetable voice",
	"wavetable.res":            "filter resonance of the wavetable voice",
	"wavetable.env_amt":        "depth of envelope modulation on the wavetable filter cutoff",
	"wavetable.attack":         "amplitude envelope attack time of the wavetable voice",
	"wavetable.decay":          "amplitude envelope decay time of the wavetable voice",
	"wavetable.sustain":        "amplitude envelope sustain level of the wavetable voice",
	"wavetable.release":        "amplitude and filter envelope release time of the wavetable voice",
	"wavetable.gain":           "output trim of the wavetable voice as a linear multiplier",
	"wavetable.octave":         "default pattern octave of the wavetable track, 0 to 6",
	"wavetable.filter":         "filter topology of the wavetable voice: svf, ladder, bandpass or highpass",
	"wavetable.drive":          "pre-filter analog soft saturation amount",
	"wavetable.sub":            "mono sub oscillator level one octave below pitch",
	"wavetable.filter_attack":  "independent filter envelope attack time when filter_decay is above zero",
	"wavetable.filter_decay":   "independent filter envelope decay time; 0 follows the amplitude envelope",
	"wavetable.filter_sustain": "independent filter envelope sustain level when filter_decay is above zero",
	"wavetable.vel_cutoff":     "velocity sensitivity shifting filter cutoff and envelope depth",
	"wavetable.keytrack":       "filter cutoff keyboard tracking around C4",
	"wavetable.glide":          "exponential portamento glide time constant on slid notes",
	"wavetable.morph_env":      "envelope modulation depth sweeping the wavetable morph position",
	"wavetable.lfo_rate":       "rate of the wavetable voice's sine LFO in Hz",
	"wavetable.lfo_morph":      "LFO modulation depth on the wavetable morph position",
	"wavetable.lfo_cutoff":     "LFO modulation depth on the wavetable filter cutoff",
	"wavetable.lfo_pitch":      "LFO vibrato depth on the wavetable voice pitch",

	"granular.source":   "built-in granular texture source: shimmer, choir, glass, warm, air, cloud, tape_pad, crystal, sub_drone or vocal_halo",
	"granular.density":  "grain spawn rate in grains per second",
	"granular.grain_ms": "duration of each Hann-windowed grain in milliseconds",
	"granular.position": "scan position through the granular source buffer",
	"granular.spray":    "deterministic timing and position jitter amount",
	"granular.pitch":    "pitch transposition offset of spawned grains in semitones",
	"granular.spread":   "stereo pan spread across spawned grains",
	"granular.attack":   "amplitude envelope attack time of the granular voice",
	"granular.decay":    "amplitude envelope decay time of the granular voice",
	"granular.sustain":  "amplitude envelope sustain level of the granular voice",
	"granular.release":  "amplitude envelope release time of the granular voice",
	"granular.gain":     "output trim of the granular voice as a linear multiplier",
	"granular.octave":   "default pattern octave of the granular track, 0 to 6",
	"granular.shimmer":  "probability and blend of octave-up (+12 st) studio shimmer grains; native only",
	"granular.warmth":   "analog soft saturation and low-mid fullness of the studio granular cloud; native only",
	"granular.width":    "stereo per-grain dispersion and Hilbert quadrature decorrelation width; native only",
}

func init() {
	for n := 1; n <= 9; n++ {
		id := "keys.organ.drawbar" + string(rune('0'+n))
		meanings[id] = "level of organ drawbar " + string(rune('0'+n)) + ", 0 to 8"
	}
}

// MeaningIDs lists the IDs the meaning tables describe, for the test that
// keeps them free of stale entries. Drum rows are listed by lane and field.
func MeaningIDs() []string {
	var ids []string
	for id := range meanings {
		ids = append(ids, id)
	}
	for key := range drumFieldMeanings {
		lane, field, ok := strings.Cut(key, ".")
		if ok {
			ids = append(ids, "drum."+lane+"."+field)
			continue
		}
		for lane := range drumLaneNames {
			if Meaning("drum."+lane+"."+key) != "" {
				if _, found := Lookup("drum." + lane + "." + key); found {
					ids = append(ids, "drum."+lane+"."+key)
				}
			}
		}
	}
	return ids
}
