package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/project"
)

// Bound the result by both row count and encoded bytes. An agent can
// inspect even a large linked cut without asking for the entire structure.
const songPlacementLimit = 128

type songPlacementPage struct {
	Total    int             `json:"total"`
	Items    []songPlacement `json:"items"`
	NextPage string          `json:"next_page,omitempty"`
}

type songPlacement struct {
	project.Placement
	EndTick int64  `json:"end_tick"`
	Kind    string `json:"kind"`
}

func (d *songDocument) readPlacements(p *project.Project, match, page string) (string, error) {
	match = strings.ToLower(strings.TrimSpace(match))
	var places []project.Placement
	if p.Arrange != nil {
		places = p.Arrange.Placements
	}
	// Sort indexes, never the project or its source ordering. Equal
	// starts keep the same order as the visible Studio timeline.
	index := make([]int, 0, len(places))
	for i := range places {
		place := &places[i]
		if match == "" || strings.Contains(strings.ToLower(place.ID+" "+place.Track+" "+place.Content), match) {
			index = append(index, i)
		}
	}
	slices.SortStableFunc(index, func(a, b int) int {
		return cmp.Compare(places[a].AtTick, places[b].AtTick)
	})
	cursor := func(at int) string {
		scope, _ := json.Marshal([]string{d.File, d.Revision, d.SourceRevision, match, strconv.Itoa(at)})
		return fmt.Sprintf("%d:%x", at, sha256.Sum256(scope))
	}
	start := 0
	if page != "" {
		raw, _, _ := strings.Cut(page, ":")
		at, err := strconv.Atoi(raw)
		if err != nil || at <= 0 || at >= len(index) || cursor(at) != page {
			return "stale_page", errors.New("placement page does not match this score and filter. Read again without page")
		}
		start = at
	}
	audio := make(map[string]bool, len(p.Tracks))
	for _, track := range p.Tracks {
		audio[track.ID] = track.Kind == "audio"
	}
	result := &songPlacementPage{Total: len(index), Items: make([]songPlacement, 0, min(songPlacementLimit, len(index)-start))}
	size := 0
	for _, i := range index[start:min(len(index), start+songPlacementLimit)] {
		place := places[i]
		kind := "pattern"
		if audio[place.Track] {
			kind = "clip"
		}
		row := songPlacement{Placement: place, EndTick: place.AtTick + place.LengthTicks, Kind: kind}
		encoded, err := json.Marshal(row)
		if err != nil {
			return "invalid_score", err
		}
		size += len(encoded) + 1
		if size > mcpResultCap-8192 {
			if len(result.Items) == 0 {
				return "too_large", errors.New("one placement exceeds the result limit")
			}
			break
		}
		result.Items = append(result.Items, row)
	}
	if end := start + len(result.Items); end < len(index) {
		result.NextPage = cursor(end)
	}
	d.Placements = result
	return "", nil
}

func (p *songPlacementPage) writeText(w io.Writer) error {
	for _, row := range p.Items {
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%d\n", row.ID, row.Track, row.Kind, row.Content, row.AtTick, row.EndTick); err != nil {
			return err
		}
	}
	if p.NextPage != "" {
		_, err := fmt.Fprintf(w, "--page %s\n", p.NextPage)
		return err
	}
	return nil
}
