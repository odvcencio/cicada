package scoreaudition

// Scores that say "a minor" and play something else, for key_reading. Each
// has a bass, and the second adds a poly voice, so two voices carry the key.

const offKeyHeader = `cicada 2
tempo 120
key a minor
seed 1

instrument pluck {
  voice poly {
    out = saw(pitch) * env(gate, 300ms) * velocity * 0.3
  }
}
`

func offKeyScore(bass, chords string) string {
	return offKeyHeader + `
track bass acid {}
track keys pluck {}
pattern line { ` + bass + ` }
pattern pad { ` + chords + ` }
scene main { bass = line keys = pad }
song { main*4 }
`
}

var offKeyScores = map[string]string{
	// An A major riff and A major chords under "key a minor".
	"a-major": offKeyScore(
		"a2 . c#3 . e3 . f#3 . a2 . b2 . e3 . c#3 .",
		"[a3 c#4 e4] . . . . . . . [d4 f#4 a4] . . . . . . ."),
	// F# major, a tritone-ish distance from A minor: few shared notes.
	"fsharp-major": offKeyScore(
		"f#2 . a#2 . c#3 . f#3 . g#2 . a#2 . c#3 . g#3 .",
		"[f#3 a#3 c#4] . . . . . . . [b3 d#4 f#4] . . . . . . ."),
	// Eb major.
	"eb-major": offKeyScore(
		"eb2 . g2 . bb2 . eb3 . ab2 . bb2 . d3 . eb3 .",
		"[eb3 g3 bb3] . . . . . . . [ab3 c4 eb4] . . . . . . ."),
	// C# minor.
	"csharp-minor": offKeyScore(
		"c#2 . e2 . g#2 . c#3 . f#2 . g#2 . b2 . c#3 .",
		"[c#3 e3 g#3] . . . . . . . [f#3 a3 c#4] . . . . . . ."),
}

// Scores that are in key: the agents-page riff, and A minor and A dorian.
var inKeyScores = map[string]string{
	"agents-riff": `cicada 2
tempo 120
key a minor
track bass acid { cutoff = 900Hz }
track drums drums {}
pattern riff { swing = 56% gate = 60% transpose = 0  a1 . c2 . e2 . a1 . a1 . c2 . g2 . e2 . }
pattern beat drums {
  bd: x... x... x... x...
  ch: ..x. ..x. ..x. ..x.
}
scene main { bass = riff drums = beat }
song { main*4 }
`,
	"a-minor": offKeyScore(
		"a2 . c3 . e3 . g3 . a2 . d3 . e3 . c3 .",
		"[a3 c4 e4] . . . . . . . [f3 a3 c4] . . . . . . ."),
}
