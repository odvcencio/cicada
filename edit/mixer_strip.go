package edit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"m31labs.dev/cicada/notation"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
)

// isStripField reports whether field is a channel strip setting of a track.
func isStripField(field string) bool {
	switch field {
	case "trim", "polarity", "stereo", "pan_left", "pan_right":
		return true
	}
	return false
}

// editStripSetting writes one channel strip setting into a track block.
func editStripSetting(source []byte, walker *walk.Walker, decl *gts.Node, declKind, owner, field string, raw json.RawMessage) ([]byte, string, string, LineRange, error) {
	if declKind != "track_decl" {
		return nil, "", "", LineRange{}, fmt.Errorf("%s is a track setting", field)
	}
	var literal string
	var err error
	switch field {
	case "trim":
		literal, err = mixerNumericLiteral(field, raw, -24, 24, .1, "dB")
	case "pan_left", "pan_right":
		literal, err = mixerNumericLiteral(field, raw, -1, 1, .01, "")
	default:
		words := map[string][]string{"polarity": {"normal", "invert"}, "stereo": {"balance", "mono", "dual"}}[field]
		value, valueErr := jsonStringOrNumber(raw)
		if valueErr != nil || !containsMixerString(words, value) {
			return nil, "", "", LineRange{}, fmt.Errorf("%s must be one of %v", field, words)
		}
		literal = value
	}
	if err != nil {
		return nil, "", "", LineRange{}, err
	}
	updated, before, after, changed, err := editOneMixerSetting(source, walker, decl, declKind, field, literal)
	if err != nil || field != "stereo" || literal == "dual" {
		return updated, before, after, changed, err
	}
	// pan_left and pan_right mean nothing outside dual, and a score that keeps
	// them is refused. Leaving dual takes them out in the same edit.
	root, newWalker, parseErr := notation.ParseTree(updated)
	if parseErr != nil {
		return nil, "", "", LineRange{}, parseErr
	}
	newDecl, _ := findMixerDecl(root, newWalker, owner)
	if newDecl == nil {
		return updated, before, after, changed, nil
	}
	var removed []string
	for _, name := range []string{"pan_left", "pan_right"} {
		next := removeBlockParam(updated, newWalker, newDecl, name)
		if bytes.Equal(next, updated) {
			continue
		}
		removed = append(removed, name)
		updated = next
		if root, newWalker, parseErr = notation.ParseTree(updated); parseErr != nil {
			return nil, "", "", LineRange{}, parseErr
		}
		if newDecl, _ = findMixerDecl(root, newWalker, owner); newDecl == nil {
			break
		}
	}
	if len(removed) > 0 {
		after += "; removed " + strings.Join(removed, " and ")
		// The range covers the whole edit: from the first changed line to the
		// end of the track block as it now reads.
		if newDecl != nil {
			changed.Start = min(changed.Start, lineNumberAt(updated, int(newDecl.StartByte())))
			changed.End = max(changed.End, lineNumberAt(updated, max(0, int(newDecl.EndByte())-1)))
		}
	}
	return updated, before, after, changed, nil
}
