package main

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/internal/styles"
)

// The style lookups sit behind variables so a test can stand in for the
// embedded cards.
var (
	lookupStyle        = styles.Style
	listStyles         = styles.Styles
	lookupStyleStarter = styles.StarterSource
	closestCardIDs     = styles.Closest
)

// nativeOnlyNewNote is what `cicada new` says when the starter it wrote renders
// natively only.
const nativeOnlyNewNote = "this starter renders natively only; the browser profile refuses it"

// styleListEntry is one entry of the `styles` list of `cicada new --list-templates --json`.
type styleListEntry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	TempoBPM   int    `json:"tempo_bpm"`
	Key        string `json:"key"`
	NativeOnly bool   `json:"native_only"`
}

func styleList() []styleListEntry {
	var out []styleListEntry
	for _, card := range listStyles() {
		out = append(out, styleListEntry{ID: card.ID, Name: card.Name, TempoBPM: card.Starter.TempoBPM, Key: card.Starter.Key, NativeOnly: card.Starter.NativeOnly})
	}
	return out
}

// resolveTemplate finds the starter for --template: an exact starter id, then
// an exact style id, then the keyword aliases. style is non-nil when a style
// card supplied the starter.
func resolveTemplate(query string) (starter createStarter, style *styles.StyleCard, ok bool) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return createStarter{}, nil, false
	}
	if starter, ok := findCreateStarter(trimmed); ok {
		return starter, nil, true
	}
	if card, found := lookupStyle(strings.ToLower(trimmed)); found {
		if source, has := lookupStyleStarter(card.ID); has {
			return createStarter{
				createStarterMeta: createStarterMeta{ID: card.ID, Title: card.Name, Genre: card.Name, BPM: card.Starter.TempoBPM, Key: card.Starter.Key, Description: card.Summary},
				Source:            string(source),
			}, &card, true
		}
	}
	if matched := matchPromptStarter(strings.ToLower(trimmed)); matched != "" {
		starter, ok := findCreateStarter(matched)
		return starter, nil, ok
	}
	return createStarter{}, nil, false
}

// unknownTemplateError is the message for a --template that is no starter,
// style or alias. It names the closest style id when there is one.
func unknownTemplateError(query string) error {
	closest := ""
	for _, id := range closestCardIDs(strings.ToLower(strings.TrimSpace(query))) {
		if _, ok := lookupStyle(id); ok {
			closest = id
			break
		}
	}
	if closest != "" {
		return fmt.Errorf("unknown template %q (closest style id: %s); run cicada new --list-templates, or a style id from `cicada styles`", query, closest)
	}
	return fmt.Errorf("unknown template %q; run cicada new --list-templates, or a style id from `cicada styles`", query)
}

// resolveAuditionTarget turns the --target value into a genre target. A genre
// name wins; a style id becomes its card's mix_target and the returned
// TargetStyle says so; anything else goes on unchanged to the genre check,
// which refuses it with unknown_target.
func resolveAuditionTarget(target string) (string, *scoreaudition.TargetStyle, error) {
	name := strings.ToLower(strings.TrimSpace(target))
	if name == "" {
		return target, nil, nil
	}
	if _, ok := scoreaudition.LookupTarget(name); ok {
		return target, nil, nil
	}
	card, ok := lookupStyle(name)
	if !ok {
		return target, nil, nil
	}
	if card.MixTarget == "" {
		return "", nil, &codedError{"style_without_target", fmt.Errorf("style %s has no mix target; pass a genre target (%s)", card.ID, strings.Join(scoreaudition.ValidTargetGenres(), ", "))}
	}
	return card.MixTarget, &scoreaudition.TargetStyle{Style: card.ID, MixTarget: card.MixTarget, Fit: card.MixTargetFit}, nil
}
