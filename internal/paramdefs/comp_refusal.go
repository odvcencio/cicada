package paramdefs

import (
	"fmt"
	"strings"
)

// CompInsertRefusalDetail says why a compressor inserted on a track has no live
// control for setting, and what to write instead. It starts with "; " so a
// caller appends it to the sentence that says the control is unavailable, and
// is "" when the fault is none of the shapes below.
//
// owners lists the tracks that insert the effect, chains the compressors of
// each such track (by track name), onMusicBus whether the music bus also
// inserts it, and settingLive whether setting is one of the live controls.
// Notation and project both call this, so a scene setting and an automation
// lane read the same.
func CompInsertRefusalDetail(effectID string, owners []string, chains map[string][]string, onMusicBus, settingLive bool, setting string) string {
	switch {
	case onMusicBus:
		return fmt.Sprintf("; compressor %s is also inserted on the music bus, and a live control needs the effect inserted on exactly one track and nowhere else: declare a separate compressor for the track", effectID)
	case len(owners) > 1:
		return fmt.Sprintf("; compressor %s is inserted on tracks %s, and the effect-name spelling needs the effect inserted on exactly one track: declare one compressor for each track, or address one track's copy by the track's name, such as %s.comp_threshold", effectID, strings.Join(owners, ", "), owners[0])
	case len(owners) == 1 && len(chains[owners[0]]) > 1:
		comps := chains[owners[0]]
		return fmt.Sprintf("; track %s inserts %d compressors (%s), and a live control needs exactly one compressor on the track: keep one compressor in its insert chain", owners[0], len(comps), strings.Join(comps, ", "))
	case !settingLive:
		return fmt.Sprintf("; only threshold, ratio, attack, release and makeup of a track compressor are live, and %s is fixed until the score is recompiled", setting)
	}
	return ""
}
