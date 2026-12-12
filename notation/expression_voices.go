package notation

import (
	"fmt"

	"m31labs.dev/cicada/kernel/voice/modal"
)

// VoiceIgnoresExpressionRow describes the voice behind a track kind when it plays no
// value of the named row. Kinds that play the row, and kinds other checks own,
// return false.
func VoiceIgnoresExpressionRow(score *Score, kind, row string) (string, bool) {
	for _, instrument := range score.Instruments {
		if instrument.Name != kind {
			continue
		}
		switch instrument.Mode {
		case "poly":
			if !scorePolyPlaysChords(score, kind) {
				return fmt.Sprintf("the voice poly instrument %s, which plays no chord in this score and so runs without note expression", kind), true
			}
		case "mono":
		default:
			return "", false
		}
		return "", false
	}
	for _, kit := range score.Kits {
		if kit.Name == kind {
			return "", false
		}
	}
	switch {
	case kind == "guitar":
		return "the guitar voice", true
	case kind == "acid":
		if row == "pressure" || row == "timbre" {
			return "the acid voice", true
		}
	default:
		if _, modeled := modal.ParseTrackKind(kind); modeled {
			return "the modeled voice " + kind, true
		}
	}
	return "", false
}

// patternsOfTrack names the patterns placed on a track: its chain, the scene
// bindings, the arrangement and the stingers.
func patternsOfTrack(score *Score, track Track) map[string]bool {
	placed := map[string]bool{}
	for _, name := range track.Chain {
		placed[name.Text] = true
	}
	for _, scene := range score.Scenes {
		for _, binding := range scene.Bindings {
			if binding.Track == track.Name {
				placed[binding.Pattern] = true
			}
		}
	}
	if score.Arrange != nil {
		for _, placement := range score.Arrange.Placements {
			if placement.Track == track.Name {
				placed[placement.Content] = true
			}
		}
	}
	if score.Live != nil {
		for _, stinger := range score.Live.Stingers {
			if stinger.Track == track.Name {
				placed[stinger.Pattern] = true
			}
		}
	}
	return placed
}

// RowIgnoredByEveryVoicePlaying reports whether the named expression row is
// ignored by the voice of every track that plays the pattern. A pattern no
// track plays has no voice to ignore it. Recording uses this to leave out rows
// that would pass no check and change no sound.
func RowIgnoredByEveryVoicePlaying(score *Score, pattern, row string) bool {
	played := false
	for _, track := range score.Tracks {
		if !patternsOfTrack(score, track)[pattern] {
			continue
		}
		played = true
		if _, ignored := VoiceIgnoresExpressionRow(score, track.Kind, row); !ignored {
			return false
		}
	}
	return played
}

// scorePolyPlaysChords mirrors GraphPolyphony on source: a voice poly
// instrument gets the four-voice pool, which plays note expression, only when
// a pattern placed on a track that uses it holds a chord. Otherwise it runs
// the eight-voice live mode, which plays no expression rows.
func scorePolyPlaysChords(score *Score, kind string) bool {
	placed := map[string]bool{}
	for _, track := range score.Tracks {
		if track.Kind != kind {
			continue
		}
		for name := range patternsOfTrack(score, track) {
			placed[name] = true
		}
	}
	for _, pattern := range score.Patterns {
		if !placed[pattern.Name] {
			continue
		}
		for _, step := range pattern.Steps {
			if len(step.ChordPitches) > 1 {
				return true
			}
		}
	}
	return false
}
