package patternmachine

import "fmt"

// Variation contains the time signature and optional source rhythm for a
// version 2 recipe. Source velocities are a snapshot of sixteenth-note
// onsets, so a saved recipe remains reproducible after its source is edited.
type Variation struct {
	Beats  int              `json:"beats" cicada:"required"`
	Unit   int              `json:"unit" cicada:"required"`
	Groups []int            `json:"groups,omitempty"`
	Mode   string           `json:"mode" cicada:"required"` // new, rhythm, or fill
	Source []int            `json:"source,omitempty"`
	Lanes  map[string][]int `json:"lanes,omitempty"`
}

func (v Variation) Validate() error {
	if v.Beats < 1 || v.Beats > 32 || v.Unit != 2 && v.Unit != 4 && v.Unit != 8 && v.Unit != 16 || v.Beats*16/v.Unit > 64 {
		return fmt.Errorf("choose a supported meter that fits in 64 steps")
	}
	if len(v.Groups) > 0 {
		sum := 0
		for _, g := range v.Groups {
			if g < 1 || g > v.Beats {
				return fmt.Errorf("invalid meter groups")
			}
			sum += g
		}
		if sum != v.Beats {
			return fmt.Errorf("meter groups must add up to the beat count")
		}
	}
	if v.Mode != "new" && v.Mode != "rhythm" && v.Mode != "fill" {
		return fmt.Errorf("choose a new rhythm, a preserved rhythm, or a fill")
	}
	if len(v.Source) > 64 {
		return fmt.Errorf("source rhythm exceeds 64 steps")
	}
	valid := func(values []int) bool {
		for _, n := range values {
			if n < 0 || n > 127 {
				return false
			}
		}
		return len(values) > 0 && len(values) <= 64
	}
	if len(v.Source) > 0 && !valid(v.Source) {
		return fmt.Errorf("invalid source rhythm")
	}
	for _, values := range v.Lanes {
		if !valid(values) {
			return fmt.Errorf("invalid source drum rhythm")
		}
		for _, n := range values {
			if n > 9 {
				return fmt.Errorf("source drum velocities must be between 0 and 9")
			}
		}
	}
	if v.Mode != "new" && len(v.Source) == 0 && len(v.Lanes) == 0 {
		return fmt.Errorf("choose a source pattern for this variation")
	}
	return nil
}

// Steps returns the number of sixteenth-note cells in the recipe.
func (r Recipe) Steps() int {
	if r.Version == 2 && r.Variation != nil && r.Variation.Unit > 0 {
		return r.Bars * r.Variation.Beats * 16 / r.Variation.Unit
	}
	return r.Bars * 16
}

func generateSongAware(r Recipe, kind string, lanes []string) (Pattern, error) {
	v := r.Variation
	cells := v.Beats * 16 / v.Unit
	length := r.Steps()
	if length > 64 {
		return Pattern{}, fmt.Errorf("pattern must fit in 64 steps")
	}
	if kind != "notes" && kind != "acid" && kind != "drums" {
		return Pattern{}, fmt.Errorf("choose an instrument or drum track")
	}
	if v.Mode != "new" && (kind == "drums" && len(v.Lanes) == 0 || kind != "drums" && len(v.Source) == 0) {
		return Pattern{}, fmt.Errorf("source pattern does not match the track")
	}
	beat := 16 / v.Unit
	accent := make([]bool, cells)
	accent[0] = true
	at := 0
	for _, g := range v.Groups {
		accent[at] = true
		at += g * beat
	}
	if kind == "drums" {
		out := Pattern{Lanes: make(map[string][]int, len(lanes))}
		for _, lane := range lanes {
			values := make([]int, length)
			source := v.Lanes[lane]
			for i := range values {
				pos, bar := i%cells, i/cells
				if v.Mode != "new" && !(v.Mode == "fill" && bar == r.Bars-1 && pos >= cells-beat) {
					if len(source) > 0 {
						values[i] = source[i%len(source)]
					}
					continue
				}
				roll := int(random(r.Seed, 20+uint64(laneStream(lane)), uint64(i)) % 100)
				fill := v.Mode == "fill" && bar == r.Bars-1 && pos >= cells-beat
				switch lane {
				case "bd":
					if pos == 0 || accent[pos] {
						values[i] = 9
					} else if pos%beat == 0 && (pos/beat)%2 == 0 {
						values[i] = 7
					}
				case "sd":
					if pos%beat == 0 && (pos/beat)%2 == 1 {
						values[i] = 9
					} else if fill && roll < r.Density {
						values[i] = 3 + int(random(r.Seed, 32, uint64(i))%4)
					}
				case "ch":
					if pos%max(1, beat/2) == 0 {
						values[i] = 3
						if pos%beat == 0 {
							values[i] = 5
						}
					}
				default:
					if roll < r.Density*r.Motion/100 {
						values[i] = 2 + int(random(r.Seed, 31, uint64(i))%3)
					}
				}
				if values[i] == 0 && roll < r.Density*r.Motion/100/2 && (fill || pos%beat != 0) {
					values[i] = 2 + int(random(r.Seed, 31, uint64(i))%3)
				}
			}
			out.Lanes[lane] = values
		}
		return out, nil
	}
	out := Pattern{Notes: make([]Step, length)}
	degrees := scales[r.Scale]
	degree := func(i int) int { return degrees[i%len(degrees)] + 12*(i/len(degrees)) }
	positions := []int{0, len(degrees) - 2, 2, len(degrees) - 1}
	order := [16]int{0, 1, 2, 3, 4, 3, 2, 1, 0, 2, 3, 5, 4, 3, 2, 1}
	for i := range out.Notes {
		pos, bar := i%cells, i/cells
		fill := v.Mode == "fill" && bar == r.Bars-1 && pos >= cells-beat
		if v.Mode != "new" && !fill {
			if v.Source[i%len(v.Source)] == 0 {
				continue
			}
		} else if !accent[pos] && pos%beat != 0 && int(random(r.Seed, 1, uint64(i))%100) >= r.Density {
			continue
		}
		root := positions[bar%len(positions)]
		index := order[(pos*4/beat)%16]
		if int(random(r.Seed, 2, uint64(i))%100) < r.Motion/3 {
			index = (index + 1 + int(random(r.Seed, 3, uint64(i))%2)) % 6
		}
		pitch := degree(root + 2*(index%3) + len(degrees)*(index/3))
		if bar%4 == 3 && (r.Scale == "minor" || r.Scale == "harmonic") && index%3 == 1 {
			pitch = degree(root) + 4 + 12*(index/3)
		}
		velocity := 65 + int(random(r.Seed, 4, uint64(i))%15)
		if accent[pos] || pos%beat == 0 {
			velocity += 14
		}
		if v.Mode != "new" && !fill {
			velocity = v.Source[i%len(v.Source)]
		}
		out.Notes[i] = Step{Pitch: 48 + r.Root + pitch, Velocity: velocity}
	}
	return out, nil
}
