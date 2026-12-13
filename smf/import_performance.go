package smf

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Played-timing import: ticks are scaled once to 960 PPQ (roundQuotient) and
// written as performed patterns, so microtiming, cross-bar gates, chords of
// any size and rapid retriggers survive. MPE member bend/pressure/timbre and
// non-MPE polyphonic aftertouch become per-note expressions; MPE master and
// non-MPE channel bend/pressure/timbre become shared ControlGroup lanes that
// keep moving after the gates they were played over have released.

type playedNote struct {
	tick, end, origEnd int64
	pitch, vel, ch     uint8
	memberChan         int
	isMember           bool
	drum               bool
	drumName           string
	lane               int
	expressions        []seq.PerformedExpression
	bound              map[*playedGroupData]bool
	frozen             bool
	finalized          bool
	order              int
	chunk              int
}

type playedGroupData struct {
	scope      string
	ch         uint8
	points     []seq.GroupPoint
	bend       float64
	pressure   float64
	timbre     float64
	nonNeutral bool
	boundSet   map[*playedNote]bool
}

func (g *playedGroupData) bind(n *playedNote) {
	if g.boundSet == nil {
		g.boundSet = map[*playedNote]bool{}
	}
	if g.boundSet[n] {
		return
	}
	g.boundSet[n] = true
	if n.bound == nil {
		n.bound = map[*playedGroupData]bool{}
	}
	n.bound[g] = true
}

type playedLane struct {
	key           string
	base          string
	desired       string
	id            string
	logical       int
	drums         bool
	mpe           bool
	ch            uint8
	synth         bool
	notes         []*playedNote
	drumHits      []*playedNote
	groups        []*playedGroupData
	companionNext int
}

type playedBuilder struct {
	lanes     []*playedLane
	laneByKey map[string]int
	groupsAll []*playedGroupData
	dropped   DroppedEvents
	notes     int
	err       error
	tempos    []playedTempoPoint
}

type playedTempoPoint struct {
	tick   int64 // 960 PPQ
	micros float64
}

func playedScale(tick int64, ppq uint16) int64 {
	if ppq == 0 {
		return tick
	}
	return roundQuotient(tick*seq.PPQ, int64(ppq))
}

func (b *playedBuilder) newGroup(scope string, ch uint8) *playedGroupData {
	g := &playedGroupData{scope: scope, ch: ch, timbre: .5}
	b.groupsAll = append(b.groupsAll, g)
	return g
}

func (b *playedBuilder) getLane(key, base string, drums, mpe bool, ch uint8, logical int) int {
	if idx, ok := b.laneByKey[key]; ok {
		return idx
	}
	if base == "" {
		base = fmt.Sprintf("midi-%d", logical+1)
	}
	lane := &playedLane{key: key, base: base, logical: logical, drums: drums, mpe: mpe, ch: ch, companionNext: 2}
	b.lanes = append(b.lanes, lane)
	idx := len(b.lanes) - 1
	b.laneByKey[key] = idx
	return idx
}

func (b *playedBuilder) addGroupToLane(laneIdx int, g *playedGroupData) {
	if g == nil {
		return
	}
	lane := b.lanes[laneIdx]
	for _, existing := range lane.groups {
		if existing == g {
			return
		}
	}
	lane.groups = append(lane.groups, g)
}

func (b *playedBuilder) companionLane(idx int) int {
	parent := b.lanes[idx]
	suffix := parent.companionNext
	parent.companionNext++
	lane := &playedLane{
		key:           fmt.Sprintf("%s#companion-%d", parent.key, suffix),
		base:          parent.base,
		desired:       fmt.Sprintf("%s-%d", parent.base, suffix),
		logical:       parent.logical,
		drums:         parent.drums,
		mpe:           parent.mpe,
		ch:            parent.ch,
		companionNext: 2,
	}
	b.lanes = append(b.lanes, lane)
	nidx := len(b.lanes) - 1
	b.laneByKey[lane.key] = nidx
	return nidx
}

func playedBendCents(data1, data2 byte, rangeSt float64) float64 {
	v := int(data2)<<7 | int(data1)
	if rangeSt <= 0 {
		rangeSt = 2
	}
	if v >= 8192 {
		return float64(v-8192) / 8191 * rangeSt * 100
	}
	return float64(v-8192) / 8192 * rangeSt * 100
}

func playedTimbre(b byte) float64 {
	switch {
	case b < 64:
		return float64(b) / 128
	case b == 64:
		return .5
	default:
		return .5 + float64(b-64)/126
	}
}

type playedChanState struct {
	bend, pressure, timbre float64
}

type playedLogical struct {
	name   string
	chunks []int
	spill  bool
}

func playedLogicals(file File) []playedLogical {
	var out []playedLogical
	indexOf := map[int]int{}
	for i, track := range file.Tracks {
		parent := -1
		spill := false
		if cut := strings.LastIndex(track.Name, " · MPE "); cut >= 0 {
			if suffix := track.Name[cut+len(" · MPE "):]; suffix != "" {
				numeric := true
				for _, r := range suffix {
					if r < '0' || r > '9' {
						numeric = false
					}
				}
				if numeric {
					base := track.Name[:cut]
					for j, other := range file.Tracks {
						if j != i && other.Name == base {
							parent = j
							spill = true
							break
						}
					}
				}
			}
		}
		if parent >= 0 {
			if pi, ok := indexOf[parent]; ok {
				out[pi].chunks = append(out[pi].chunks, i)
				indexOf[i] = pi
				continue
			}
		}
		indexOf[i] = len(out)
		out = append(out, playedLogical{name: track.Name, chunks: []int{i}, spill: spill})
	}
	return out
}

type playedItem struct {
	tick  int64
	prio  int
	order int
	kind  int // 0 event, 1 note on, 2 note off
	ev    ChannelEvent
	note  *playedNote
}

type playedReplay struct {
	b         *playedBuilder
	file      File
	logical   playedLogical
	logicalIx int
	ppq       uint16
	trackEnd  int64
	notes     []*playedNote

	state       [16]playedChanState
	poly        [16]map[uint8]float64
	sustain     [16]bool
	sustained   [16][]*playedNote
	rangeSt     [16]float64
	explicitRng [16]bool
	coarse      [16]float64
	fine        [16]float64
	rpnMSB      [16]int
	rpnLSB      [16]int
	zoneLoCount uint8
	zoneUpCount uint8
	zoneRngLo   float64
	zoneRngUp   float64

	masterGroups map[uint8]*playedGroupData
	chanGroups   map[uint8]*playedGroupData
}

func (r *playedReplay) isMaster(ch uint8) bool {
	return (ch == 0 && r.zoneLoCount > 0) || (ch == 15 && r.zoneUpCount > 0)
}

func (r *playedReplay) memberZone(ch uint8) (bool, bool) {
	if r.isMaster(ch) {
		return false, false
	}
	if r.zoneLoCount > 0 && ch >= 1 && ch <= r.zoneLoCount {
		return true, false
	}
	if r.zoneUpCount > 0 && ch < 15 && ch >= 15-r.zoneUpCount {
		return true, true
	}
	return false, false
}

func (r *playedReplay) effectiveRange(ch uint8) float64 {
	if r.explicitRng[ch] {
		return r.rangeSt[ch]
	}
	if member, upper := r.memberZone(ch); member {
		if upper {
			return r.zoneRngUp
		}
		return r.zoneRngLo
	}
	return r.rangeSt[ch]
}

func (r *playedReplay) snapshot(ch uint8) seq.Expression {
	s := r.state[ch]
	return seq.Expression{Set: true, PitchCents: float32(s.bend), Pressure: float32(s.pressure), Timbre: float32(s.timbre)}
}

func playedNeutralParams(p seq.Expression) bool {
	return p.PitchCents == 0 && p.Pressure == 0 && p.Timbre == .5 && p.VibratoDepthCents == 0 && p.VibratoRateHz == 0
}

func playedNeutralControls(c expression.Controls) bool {
	return c.PitchCents == 0 && c.Pressure == 0 && c.Timbre == .5
}

func (r *playedReplay) addPoint(n *playedNote, absTick int64, p seq.Expression) {
	rel := absTick - n.tick
	if rel < 0 {
		rel = 0
	}
	n.expressions = append(n.expressions, seq.PerformedExpression{Tick: rel, Params: p})
}

func (r *playedReplay) recordGroup(g *playedGroupData, tick int64) {
	g.bend = r.state[g.ch].bend
	g.pressure = r.state[g.ch].pressure
	g.timbre = r.state[g.ch].timbre
	point := seq.GroupPoint{Tick: tick, Value: expression.Controls{PitchCents: float32(g.bend), Pressure: float32(g.pressure), Timbre: float32(g.timbre)}}
	if len(g.points) > 0 && g.points[len(g.points)-1].Tick == tick {
		g.points[len(g.points)-1] = point
		return
	}
	g.points = append(g.points, point)
}

func (r *playedReplay) masterGroup(ch uint8) *playedGroupData {
	if g, ok := r.masterGroups[ch]; ok {
		return g
	}
	scope := "master-lower"
	if ch == 15 {
		scope = "master-upper"
	}
	g := r.b.newGroup(scope, ch)
	r.masterGroups[ch] = g
	return g
}

func (r *playedReplay) chanGroup(ch uint8) *playedGroupData {
	if g, ok := r.chanGroups[ch]; ok {
		return g
	}
	g := r.b.newGroup("channel", ch)
	r.chanGroups[ch] = g
	return g
}

func (r *playedReplay) attachGroups(laneIdx int) {
	lane := r.b.lanes[laneIdx]
	if lane.drums {
		return
	}
	if lane.mpe {
		if g, ok := r.masterGroups[0]; ok {
			r.b.addGroupToLane(laneIdx, g)
		}
		if g, ok := r.masterGroups[15]; ok {
			r.b.addGroupToLane(laneIdx, g)
		}
		return
	}
	if g, ok := r.chanGroups[lane.ch]; ok {
		r.b.addGroupToLane(laneIdx, g)
	}
}

func (r *playedReplay) laneFor(n *playedNote) int {
	base := importIdentifier(r.logical.name)
	if n.drum {
		key := fmt.Sprintf("L%d|drums|9", r.logicalIx)
		return r.b.getLane(key, base, true, false, 9, r.logicalIx)
	}
	if n.isMember {
		key := fmt.Sprintf("L%d|mpe", r.logicalIx)
		return r.b.getLane(key, base, false, true, n.ch, r.logicalIx)
	}
	key := fmt.Sprintf("L%d|chan|%d", r.logicalIx, n.ch)
	return r.b.getLane(key, base, false, false, n.ch, r.logicalIx)
}

func (r *playedReplay) bindMasterOnset(n *playedNote) {
	if n.isMember {
		_, upper := r.memberZone(n.ch)
		master := uint8(0)
		if upper {
			master = 15
		}
		if g, ok := r.masterGroups[master]; ok {
			s := r.state[master]
			if s.bend != 0 || s.pressure != 0 || s.timbre != .5 {
				g.bind(n)
			}
		}
		return
	}
	if g, ok := r.chanGroups[n.ch]; ok {
		s := r.state[n.ch]
		if s.bend != 0 || s.pressure != 0 || s.timbre != .5 {
			g.bind(n)
		}
	}
}

func (r *playedReplay) noteOn(n *playedNote) {
	if member, _ := r.memberZone(n.ch); member {
		n.isMember = true
		n.memberChan = int(n.ch)
	} else {
		n.memberChan = -1
	}
	if n.ch == 9 && !n.isMember {
		name, ok := importGMDrumLane(n.pitch)
		if !ok {
			r.b.err = fmt.Errorf("MIDI import: drum note %d has no GM lane", n.pitch)
			return
		}
		n.drum = true
		n.drumName = name
	}
	idx := r.laneFor(n)
	n.lane = idx
	r.attachGroups(idx)
	lane := r.b.lanes[idx]
	if n.drum {
		lane.drumHits = append(lane.drumHits, n)
		return
	}
	lane.notes = append(lane.notes, n)
	r.bindMasterOnset(n)
	if n.isMember {
		if p := r.snapshot(n.ch); !playedNeutralParams(p) {
			r.addPoint(n, n.tick, p)
		}
		return
	}
	if v, ok := r.poly[n.ch][n.pitch]; ok && v != 0 {
		r.addPoint(n, n.tick, seq.Expression{Set: true, Timbre: .5, Pressure: float32(v)})
	}
}

func (r *playedReplay) finalizeSustained(ch uint8, tick int64) {
	for _, n := range r.sustained[ch] {
		if tick > n.origEnd && tick > n.tick {
			n.end = tick
		}
		n.finalized = true
	}
	r.sustained[ch] = nil
}

func (r *playedReplay) finalizeChannel(ch uint8, tick int64) {
	r.finalizeSustained(ch, tick)
	for _, n := range r.notes {
		if n.ch == ch && !n.finalized && !n.drum {
			if tick > n.tick && tick < n.end {
				n.end = tick
			}
			n.finalized = true
		}
	}
}

func (r *playedReplay) routeControl(ch uint8, tick int64) {
	if member, _ := r.memberZone(ch); member {
		p := r.snapshot(ch)
		for _, n := range r.notes {
			if n.isMember && n.memberChan == int(ch) && !n.finalized && !n.frozen && !n.drum {
				r.addPoint(n, tick, p)
			}
		}
		return
	}
	if r.isMaster(ch) {
		g := r.masterGroup(ch)
		r.recordGroup(g, tick)
		for _, n := range r.notes {
			if n.drum || n.finalized || !n.isMember {
				continue
			}
			_, nUpper := r.memberZone(n.ch)
			if (ch == 15) == nUpper {
				g.bind(n)
				r.b.addGroupToLane(n.lane, g)
			}
		}
		return
	}
	if ch == 9 {
		return // drum channel: recognized, nothing pitched to attach to
	}
	g := r.chanGroup(ch)
	r.recordGroup(g, tick)
	for _, n := range r.notes {
		if n.drum || n.finalized || n.ch != ch {
			continue
		}
		g.bind(n)
		r.b.addGroupToLane(n.lane, g)
	}
}

func (r *playedReplay) applyRange(ch uint8) {
	v := r.coarse[ch] + r.fine[ch]/100
	r.rangeSt[ch] = v
	r.explicitRng[ch] = true
	if ch == 0 {
		r.zoneRngLo = v
	}
	if ch == 15 {
		r.zoneRngUp = v
	}
}

func (r *playedReplay) event(ev ChannelEvent) {
	ch := ev.Status & 0x0f
	hi := ev.Status & 0xf0
	tick := playedScale(ev.Tick, r.ppq)
	switch hi {
	case 0xe0:
		r.state[ch].bend = playedBendCents(ev.Data1, ev.Data2, r.effectiveRange(ch))
		r.routeControl(ch, tick)
	case 0xd0:
		r.state[ch].pressure = float64(ev.Data1) / 127
		r.routeControl(ch, tick)
	case 0xa0:
		v := float64(ev.Data2) / 127
		if r.poly[ch] == nil {
			r.poly[ch] = map[uint8]float64{}
		}
		r.poly[ch][ev.Data1] = v
		for _, n := range r.notes {
			if n.drum || n.finalized || n.frozen || n.ch != ch || n.pitch != ev.Data1 {
				continue
			}
			if n.isMember {
				p := r.snapshot(ch)
				p.Pressure = float32(v)
				r.addPoint(n, tick, p)
			} else {
				r.addPoint(n, tick, seq.Expression{Set: true, Timbre: .5, Pressure: float32(v)})
			}
		}
	case 0xb0:
		switch ev.Data1 {
		case 64:
			down := ev.Data2 >= 64
			was := r.sustain[ch]
			r.sustain[ch] = down
			if was && !down {
				r.finalizeSustained(ch, tick)
				if r.isMaster(ch) {
					for mc := uint8(1); mc <= 14; mc++ {
						member, upper := r.memberZone(mc)
						if member && ((ch == 15) == upper) && !r.sustain[mc] {
							r.finalizeSustained(mc, tick)
						}
					}
					if ch == 0 && r.zoneLoCount == 15 && !r.sustain[15] {
						r.finalizeSustained(15, tick)
					}
				}
			}
		case 74:
			r.state[ch].timbre = playedTimbre(ev.Data2)
			r.routeControl(ch, tick)
		case 100:
			r.rpnLSB[ch] = int(ev.Data2)
		case 101:
			r.rpnMSB[ch] = int(ev.Data2)
		case 6:
			if r.rpnMSB[ch] == 0 && r.rpnLSB[ch] == 0 {
				r.coarse[ch] = float64(ev.Data2)
				r.applyRange(ch)
			} else if r.rpnMSB[ch] == 0 && r.rpnLSB[ch] == 6 {
				if ch == 0 {
					r.zoneLoCount = min(ev.Data2, 15)
				} else if ch == 15 {
					r.zoneUpCount = min(ev.Data2, 14)
				}
			} else {
				r.b.dropped.Controller++
			}
		case 38:
			if r.rpnMSB[ch] == 0 && r.rpnLSB[ch] == 0 {
				r.fine[ch] = float64(ev.Data2)
				r.applyRange(ch)
			} else {
				r.b.dropped.Controller++
			}
		case 120, 123:
			r.finalizeChannel(ch, tick)
		case 121:
			r.state[ch] = playedChanState{timbre: .5}
			r.poly[ch] = map[uint8]float64{}
			r.explicitRng[ch] = false
			r.rangeSt[ch] = 2
			r.coarse[ch] = 2
			r.fine[ch] = 0
			if ch == 0 {
				r.zoneRngLo = 48
			}
			if ch == 15 {
				r.zoneRngUp = 48
			}
			if r.sustain[ch] {
				r.sustain[ch] = false
				r.finalizeSustained(ch, tick)
			}
		default:
			r.b.dropped.Controller++
		}
	case 0xc0:
		r.b.dropped.Program++
	case 0x90, 0x80:
		// Note messages live in TrackChunk.Notes; nothing to attach.
	default:
		r.b.dropped.Controller++
	}
}

func (r *playedReplay) sustainHeld(ch uint8) bool {
	if r.sustain[ch] {
		return true
	}
	if member, upper := r.memberZone(ch); member {
		if upper {
			return r.sustain[15]
		}
		return r.sustain[0]
	}
	return false
}

func (r *playedReplay) noteOff(n *playedNote) {
	if n.drum || n.lane < 0 {
		n.finalized = true
		return
	}
	if r.sustainHeld(n.ch) {
		n.frozen = true
		r.sustained[n.ch] = append(r.sustained[n.ch], n)
		return
	}
	n.finalized = true
}

func (r *playedReplay) run() {
	var items []playedItem
	order := 0
	for _, n := range r.notes {
		items = append(items, playedItem{tick: n.tick, prio: 3, order: order, kind: 1, note: n})
		order++
		items = append(items, playedItem{tick: n.origEnd, prio: 1, order: order, kind: 2, note: n})
		order++
	}
	for _, ci := range r.logical.chunks {
		for _, ev := range r.file.Tracks[ci].Events {
			prio := 2
			if ev.BeforeRelease {
				prio = 0
			}
			items = append(items, playedItem{tick: playedScale(ev.Tick, r.ppq), prio: prio, order: order, kind: 0, ev: ev})
			order++
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].tick != items[j].tick {
			return items[i].tick < items[j].tick
		}
		if items[i].prio != items[j].prio {
			return items[i].prio < items[j].prio
		}
		return items[i].order < items[j].order
	})
	for _, item := range items {
		switch item.kind {
		case 0:
			r.event(item.ev)
		case 1:
			r.noteOn(item.note)
			if r.b.err != nil {
				return
			}
		case 2:
			r.noteOff(item.note)
		}
	}
	for ch := uint8(0); ch < 16; ch++ {
		r.finalizeSustained(ch, r.trackEnd)
	}
	// In-memory shared lanes that were not expanded into events (a file with
	// groups but no note gestures) keep their own lane.
	for _, ci := range r.logical.chunks {
		for _, g := range r.file.Tracks[ci].Groups {
			target := -1
			for _, n := range r.notes {
				if n.chunk == ci && !n.drum && n.lane >= 0 {
					target = n.lane
					break
				}
			}
			if target < 0 || len(g.Points) == 0 {
				continue
			}
			gd := r.b.newGroup("shared", 0)
			for _, p := range g.Points {
				gd.points = append(gd.points, seq.GroupPoint{Tick: playedScale(p.Tick, r.ppq), Value: p.Value})
			}
			sort.SliceStable(gd.points, func(i, j int) bool { return gd.points[i].Tick < gd.points[j].Tick })
			r.b.addGroupToLane(target, gd)
			first, last := gd.points[0].Tick, gd.points[len(gd.points)-1].Tick
			for _, n := range r.b.lanes[target].notes {
				if n.tick < last && n.end > first || last == first {
					gd.bind(n)
				}
			}
		}
	}
}

func (b *playedBuilder) resolveOverlaps() {
	initial := len(b.lanes)
	for li := 0; li < initial; li++ {
		lane := b.lanes[li]
		if lane.drums || len(lane.notes) == 0 {
			continue
		}
		notes := append([]*playedNote(nil), lane.notes...)
		sort.SliceStable(notes, func(i, j int) bool {
			if notes[i].tick != notes[j].tick {
				return notes[i].tick < notes[j].tick
			}
			if notes[i].pitch != notes[j].pitch {
				return notes[i].pitch < notes[j].pitch
			}
			return notes[i].order < notes[j].order
		})
		type key struct {
			lane     int
			identity int
			pitch    uint8
		}
		lastByIdentity := map[key]*playedNote{}
		var kept []*playedNote
		identityOf := func(n *playedNote) int {
			if n.isMember {
				return n.memberChan
			}
			return int(n.ch)
		}
		for _, n := range notes {
			id := identityOf(n)
			if prev, ok := lastByIdentity[key{li, id, n.pitch}]; ok && prev.end > n.tick && prev.lane == li {
				if n.tick <= prev.tick {
					prev.end = prev.tick + 1
					n.tick = prev.tick + 1
					if n.end <= n.tick {
						n.end = n.tick + 1
					}
					n.origEnd = n.end
				} else {
					prev.end = n.tick
				}
			}
			collides := false
			for _, other := range kept {
				if other.pitch == n.pitch && identityOf(other) != id && other.tick < n.end && n.tick < other.end {
					collides = true
					break
				}
			}
			if collides {
				nidx := b.companionLane(li)
				n.lane = nidx
				b.lanes[nidx].notes = append(b.lanes[nidx].notes, n)
				for g := range n.bound {
					b.addGroupToLane(nidx, g)
				}
				lastByIdentity[key{nidx, id, n.pitch}] = n
				continue
			}
			kept = append(kept, n)
			lastByIdentity[key{li, id, n.pitch}] = n
		}
		lane.notes = kept
	}
}

func playedCleanupNote(n *playedNote) {
	dur := n.end - n.tick
	var out []seq.PerformedExpression
	pts := append([]seq.PerformedExpression(nil), n.expressions...)
	sort.SliceStable(pts, func(i, j int) bool { return pts[i].Tick < pts[j].Tick })
	for _, p := range pts {
		if p.Tick < 0 || p.Tick > dur {
			continue
		}
		if len(out) > 0 && out[len(out)-1].Tick == p.Tick {
			out[len(out)-1] = p // latest at this tick wins
			continue
		}
		out = append(out, p)
	}
	var deduped []seq.PerformedExpression
	for _, p := range out {
		if len(deduped) > 0 && deduped[len(deduped)-1].Params == p.Params {
			continue
		}
		deduped = append(deduped, p)
	}
	for len(deduped) > 0 && playedNeutralParams(deduped[0].Params) {
		deduped = deduped[1:]
	}
	n.expressions = deduped
}

func playedCleanupGroup(g *playedGroupData) {
	pts := append([]seq.GroupPoint(nil), g.points...)
	sort.SliceStable(pts, func(i, j int) bool { return pts[i].Tick < pts[j].Tick })
	var out []seq.GroupPoint
	for _, p := range pts {
		if p.Tick < 0 {
			continue
		}
		if len(out) > 0 && out[len(out)-1].Tick == p.Tick {
			out[len(out)-1] = p
			continue
		}
		out = append(out, p)
	}
	var deduped []seq.GroupPoint
	for _, p := range out {
		if len(deduped) > 0 && deduped[len(deduped)-1].Value == p.Value {
			continue
		}
		deduped = append(deduped, p)
	}
	for len(deduped) > 0 && playedNeutralControls(deduped[0].Value) {
		deduped = deduped[1:]
	}
	g.points = deduped
	g.nonNeutral = false
	for _, p := range deduped {
		if !playedNeutralControls(p.Value) {
			g.nonNeutral = true
			break
		}
	}
	if !g.nonNeutral {
		g.points = nil
	}
}

func (b *playedBuilder) secondsAt(tick int64) float64 {
	if len(b.tempos) == 0 {
		return float64(tick) * 500000 / (float64(seq.PPQ) * 1e6)
	}
	sec := 0.0
	for i, p := range b.tempos {
		nextTick := int64(1) << 62
		if i+1 < len(b.tempos) {
			nextTick = b.tempos[i+1].tick
		}
		if tick < p.tick {
			break
		}
		end := tick
		if end > nextTick {
			end = nextTick
		}
		sec += float64(end-p.tick) * p.micros / (float64(seq.PPQ) * 1e6)
		if tick <= nextTick {
			break
		}
	}
	return sec
}

func (b *playedBuilder) extractVibrato(n *playedNote) {
	pts := n.expressions
	if len(pts) < 5 {
		return
	}
	var extrema []int
	for i := 1; i < len(pts)-1; i++ {
		d1 := float64(pts[i].Params.PitchCents - pts[i-1].Params.PitchCents)
		d2 := float64(pts[i+1].Params.PitchCents - pts[i].Params.PitchCents)
		if d1*d2 < 0 {
			extrema = append(extrema, i)
		}
	}
	if len(extrema) < 3 {
		return
	}
	absTick := func(i int) int64 { return n.tick + pts[i].Tick }
	applyChain := func(chain []int) {
		if len(chain) < 3 {
			return
		}
		startIdx := max(0, chain[0]-1)
		endIdx := min(len(pts)-1, chain[len(chain)-1]+1)
		loP, hiP := pts[startIdx].Params.Pressure, pts[startIdx].Params.Pressure
		loT, hiT := pts[startIdx].Params.Timbre, pts[startIdx].Params.Timbre
		loB, hiB := pts[chain[0]].Params.PitchCents, pts[chain[0]].Params.PitchCents
		for i := startIdx; i <= endIdx; i++ {
			loP = min(loP, pts[i].Params.Pressure)
			hiP = max(hiP, pts[i].Params.Pressure)
			loT = min(loT, pts[i].Params.Timbre)
			hiT = max(hiT, pts[i].Params.Timbre)
		}
		if hiP-loP > .02 || hiT-loT > .02 {
			return
		}
		for _, ix := range chain {
			loB = min(loB, pts[ix].Params.PitchCents)
			hiB = max(hiB, pts[ix].Params.PitchCents)
		}
		peakToPeak := float64(hiB - loB)
		if peakToPeak < 2 {
			return
		}
		var half []float64
		for i := 1; i < len(chain); i++ {
			half = append(half, b.secondsAt(absTick(chain[i]))-b.secondsAt(absTick(chain[i-1])))
		}
		meanHalf := 0.0
		for _, h := range half {
			meanHalf += h
		}
		meanHalf /= float64(len(half))
		if meanHalf <= 0 {
			return
		}
		rate := 1 / (2 * meanHalf)
		if rate <= 0 || rate > 100 {
			return
		}
		center := (float32(hiB) + float32(loB)) / 2
		depth := float32(peakToPeak) / 2
		steadyAt := func(idx int) bool {
			p := pts[idx].Params
			return p.PitchCents >= loB-1 && p.PitchCents <= hiB+1 &&
				p.Pressure >= loP-.02 && p.Pressure <= hiP+.02 &&
				p.Timbre >= loT-.02 && p.Timbre <= hiT+.02
		}
		for startIdx > 0 && steadyAt(startIdx-1) {
			startIdx--
		}
		for endIdx+1 < len(pts) && steadyAt(endIdx+1) {
			endIdx++
		}
		for i := startIdx; i <= endIdx; i++ {
			pts[i].Params.PitchCents = center
			pts[i].Params.VibratoDepthCents = depth
			pts[i].Params.VibratoRateHz = float32(rate)
		}
	}
	var chain []int
	for _, ix := range extrema {
		if len(chain) < 2 {
			chain = append(chain, ix)
			continue
		}
		meanHalf := 0.0
		for i := 1; i < len(chain); i++ {
			meanHalf += b.secondsAt(absTick(chain[i])) - b.secondsAt(absTick(chain[i-1]))
		}
		meanHalf /= float64(len(chain) - 1)
		newInterval := b.secondsAt(absTick(ix)) - b.secondsAt(absTick(chain[len(chain)-1]))
		if meanHalf > 0 && (newInterval < meanHalf*.7 || newInterval > meanHalf*1.43) {
			applyChain(chain)
			chain = []int{ix}
			continue
		}
		chain = append(chain, ix)
	}
	applyChain(chain)
	deduped := pts[:0]
	for _, p := range pts {
		if len(deduped) > 0 && deduped[len(deduped)-1].Params == p.Params {
			continue
		}
		deduped = append(deduped, p)
	}
	n.expressions = deduped
}

func (b *playedBuilder) thinDense() {
	var ticks []int64
	for _, lane := range b.lanes {
		for _, n := range lane.notes {
			for _, p := range n.expressions {
				ticks = append(ticks, n.tick+p.Tick)
			}
		}
	}
	seen := map[*playedGroupData]bool{}
	for _, lane := range b.lanes {
		for _, g := range lane.groups {
			if !g.nonNeutral || seen[g] {
				continue
			}
			seen[g] = true
			for _, p := range g.points {
				ticks = append(ticks, p.Tick)
			}
		}
	}
	if len(ticks) == 0 {
		return
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i] < ticks[j] })
	maxWindow := 0
	j := 0
	for i := range ticks {
		if j < i {
			j = i
		}
		for j < len(ticks) && ticks[j] < ticks[i]+112 {
			j++
		}
		maxWindow = max(maxWindow, j-i)
	}
	if maxWindow <= 240 {
		return
	}
	factor := (maxWindow + 239) / 240
	thinPlayed := func(n int, keep func(int) bool) []int {
		var keepIdx []int
		for i := 0; i < n; i++ {
			if i%factor == 0 || i == n-1 || keep(i) {
				keepIdx = append(keepIdx, i)
			}
		}
		return keepIdx
	}
	_ = thinPlayed
	for _, lane := range b.lanes {
		for _, n := range lane.notes {
			if len(n.expressions) == 0 {
				continue
			}
			var out []seq.PerformedExpression
			for i, p := range n.expressions {
				if i%factor == 0 || i == len(n.expressions)-1 {
					out = append(out, p)
				}
			}
			n.expressions = out
		}
	}
	seen = map[*playedGroupData]bool{}
	for _, lane := range b.lanes {
		for _, g := range lane.groups {
			if !g.nonNeutral || seen[g] {
				continue
			}
			seen[g] = true
			var out []seq.GroupPoint
			for i, p := range g.points {
				if i%factor == 0 || i == len(g.points)-1 {
					out = append(out, p)
				}
			}
			g.points = out
		}
	}
}

func playedKeySignature(file File) string {
	type cand struct {
		tick    int64
		order   int
		sharps  int
		minor   bool
	}
	var cands []cand
	order := 0
	for _, track := range file.Tracks {
		for _, meta := range track.Meta {
			if meta.Type == 0x59 && len(meta.Data) >= 2 {
				s := int(int8(meta.Data[0]))
				if s >= -7 && s <= 7 {
					cands = append(cands, cand{meta.Tick, order, s, meta.Data[1] != 0})
				}
			}
			order++
		}
	}
	if len(cands) == 0 {
		return ""
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].tick < cands[j].tick })
	c := cands[0]
	major := [15]string{"cb", "gb", "db", "ab", "eb", "bb", "f", "c", "g", "d", "a", "e", "b", "f#", "c#"}
	minor := [15]string{"ab", "eb", "bb", "f", "c", "g", "d", "a", "e", "b", "f#", "c#", "g#", "d#", "a#"}
	if c.minor {
		return minor[c.sharps+7] + " minor"
	}
	return major[c.sharps+7] + " major"
}

type playedMarker struct {
	tick int64
	id   string
}

func playedMarkers(file File, totalTicks int64) []playedMarker {
	used := map[string]bool{}
	var out []playedMarker
	n := 0
	for _, track := range file.Tracks {
		for _, meta := range track.Meta {
			if meta.Type != 0x06 {
				continue
			}
			n++
			id := importIdentifier(string(meta.Data))
			if id != "" && !importNameParses(id) {
				id = ""
			}
			if id == "" {
				id = fmt.Sprintf("marker-%d", n)
			}
			base := id
			for suffix := 2; used[id]; suffix++ {
				id = fmt.Sprintf("%s-%d", base, suffix)
			}
			used[id] = true
			tick := playedScale(meta.Tick, file.PPQ)
			if tick < 0 || tick > totalTicks {
				continue
			}
			out = append(out, playedMarker{tick: tick, id: id})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].tick < out[j].tick })
	return out
}

func playedBPM(milli int64) string {
	if milli%1000 == 0 {
		return strconv.FormatInt(milli/1000, 10)
	}
	return fmt.Sprintf("%d.%03d", milli/1000, milli%1000)
}

func (b *playedBuilder) assignIDs() {
	used := map[string]bool{}
	for _, lane := range b.lanes {
		cand := lane.desired
		if cand == "" {
			cand = lane.base
		}
		if cand != "" && !importNameParses(cand) {
			cand = ""
		}
		if cand == "" {
			cand = fmt.Sprintf("midi-%d", lane.logical+1)
		}
		id := cand
		for suffix := 2; used[id]; suffix++ {
			id = fmt.Sprintf("%s-%d", cand, suffix)
		}
		used[id] = true
		lane.id = id
	}
}

func playedSegmentTooBig(lane *playedLane, start, end int64) bool {
	notes, points := 0, 0
	for _, n := range lane.notes {
		if n.tick < end && n.end > start {
			notes++
			points += len(n.expressions)
		}
	}
	for _, g := range lane.groups {
		if !g.nonNeutral {
			continue
		}
		for _, p := range g.points {
			if p.Tick >= start && p.Tick < end {
				points++
			}
		}
	}
	return notes > seq.MaxPerformanceNotes || points > seq.MaxPerformanceExpressions
}

func playedSegments(lane *playedLane, total, barTicks int64) [][2]int64 {
	var segs [][2]int64
	for start := int64(0); start < total; {
		end := min(total, start+barTicks)
		for end < total && !playedSegmentTooBig(lane, start, end+barTicks) {
			end += barTicks
		}
		if playedSegmentTooBig(lane, start, end) {
			for end < total && playedSegmentTooBig(lane, start, end+30) {
				end += 30
			}
			if end <= start {
				end = min(total, start+30)
			}
		}
		segs = append(segs, [2]int64{start, end})
		start = end
	}
	return segs
}

func (b *playedBuilder) emitMelodicLane(out *strings.Builder, lane *playedLane, total, barTicks int64, placeIDs *[]string, places *[]string) {
	segs := playedSegments(lane, total, barTicks)
	for si, seg := range segs {
		start, end := seg[0], seg[1]
		length := end - start
		if length < 1 {
			continue
		}
		type clipped struct {
			note  seq.PerformedNote
			src   *playedNote
			absTk int64
		}
		var clips []clipped
		for _, n := range lane.notes {
			if n.tick >= end || n.end <= start {
				continue
			}
			ct := max(n.tick, start)
			ce := min(n.end, end)
			if ce <= ct {
				continue
			}
			cn := seq.PerformedNote{Tick: ct - start, EndTick: ce - start, Note: n.pitch, Velocity: n.vel}
			var exprs []seq.PerformedExpression
			if ct > n.tick {
				var carry *seq.Expression
				for _, p := range n.expressions {
					if n.tick+p.Tick <= ct {
						pp := p.Params
						carry = &pp
					}
				}
				if carry != nil && !playedNeutralParams(*carry) {
					exprs = append(exprs, seq.PerformedExpression{Tick: 0, Params: *carry})
				}
			}
			for _, p := range n.expressions {
				abs := n.tick + p.Tick
				if abs < ct || abs > ce {
					continue
				}
				rel := abs - ct
				dup := false
				for _, e := range exprs {
					if e.Tick == rel {
						dup = true
					}
				}
				if !dup {
					exprs = append(exprs, seq.PerformedExpression{Tick: rel, Params: p.Params})
				}
			}
			sort.SliceStable(exprs, func(i, j int) bool { return exprs[i].Tick < exprs[j].Tick })
			cn.Expressions = exprs
			clips = append(clips, clipped{note: cn, src: n, absTk: ct})
		}
		if len(clips) == 0 {
			continue
		}
		sort.SliceStable(clips, func(i, j int) bool {
			if clips[i].note.Tick != clips[j].note.Tick {
				return clips[i].note.Tick < clips[j].note.Tick
			}
			return clips[i].note.Note < clips[j].note.Note
		})
		var segGroups []seq.ControlGroup
		groupIndex := map[*playedGroupData]int{}
		for _, c := range clips {
			for g := range c.src.bound {
				if !g.nonNeutral {
					continue
				}
				hasPoint := false
				for _, p := range g.points {
					if p.Tick >= start && p.Tick < end {
						hasPoint = true
						break
					}
				}
				if !hasPoint {
					continue
				}
				if _, ok := groupIndex[g]; ok {
					continue
				}
				var pts []seq.GroupPoint
				for _, p := range g.points {
					if p.Tick >= start && p.Tick < end {
						pts = append(pts, seq.GroupPoint{Tick: p.Tick - start, Value: p.Value})
					}
				}
				if len(pts) == 0 {
					continue
				}
				name := "gesture-group"
				if len(segGroups) > 0 {
					name = fmt.Sprintf("gesture-group-%d", len(segGroups)+1)
				}
				groupIndex[g] = len(segGroups) + 1
				segGroups = append(segGroups, seq.ControlGroup{Name: name, Points: pts})
			}
		}
		for i := range clips {
			clips[i].note.Group = 0
			for g := range clips[i].src.bound {
				if ix, ok := groupIndex[g]; ok {
					clips[i].note.Group = uint16(ix)
					break
				}
			}
		}
		patternID := fmt.Sprintf("%s-seg-%d", lane.id, si+1)
		fmt.Fprintf(out, "pattern %s performance length=%dticks {\n", patternID, length)
		for _, g := range segGroups {
			out.WriteString(notation.PerformedGroupSource(g))
		}
		for _, c := range clips {
			out.WriteString(notation.PerformedNoteSource(c.note, segGroups...))
		}
		out.WriteString("}\n")
		placeID := fmt.Sprintf("%s-place-%d", lane.id, si+1)
		*placeIDs = append(*placeIDs, placeID)
		*places = append(*places, fmt.Sprintf("place %s %s %s { at = %dticks length = %dticks }", placeID, lane.id, patternID, start, length))
	}
}

func playedDrumHitToken(vel uint8) string {
	if vel == 127 {
		return "X"
	}
	if vel == 100 {
		return "x"
	}
	d := (int(vel) + 7) / 14
	d = max(1, min(9, d))
	return "x" + strconv.Itoa(d)
}

func (b *playedBuilder) emitDrumLane(out *strings.Builder, lane *playedLane, total, barTicks int64, places *[]string, report *ImportReport) {
	type gridPlan struct {
		grid, placement int64
	}
	var plans []gridPlan
	for _, cand := range []int64{30, 60, 80, 120, 160, 240} {
		if barTicks%cand != 0 {
			continue
		}
		if barTicks/cand <= 64 {
			plans = append(plans, gridPlan{cand, barTicks})
		} else if (barTicks/2)%cand == 0 && (barTicks/2)/cand <= 64 {
			plans = append(plans, gridPlan{cand, barTicks / 2})
		}
	}
	if barTicks%240 == 0 {
		for mult := int64(2); mult*barTicks/240 <= 64 && mult*barTicks <= total; mult++ {
			plans = append(plans, gridPlan{240, mult * barTicks})
		}
	}
	if len(plans) == 0 {
		plans = append(plans, gridPlan{240, barTicks})
	}
	for pi, plan := range plans {
		grid, placement := plan.grid, plan.placement
		steps := int(placement / grid)
		var segOut strings.Builder
		var segPlaces []string
		segMerged := 0
		pool := map[string]string{}
		overflow := false
		for start := int64(0); start < total; start += placement {
			end := min(total, start+placement)
			segSteps := int((end - start) / grid)
			if segSteps <= 0 {
				segSteps = steps
			}
			type cellKey struct {
				drum string
				cell int
			}
			counts := map[cellKey]int{}
			loudest := map[cellKey]uint8{}
			for _, h := range lane.drumHits {
				if h.tick < start || h.tick >= end {
					continue
				}
				cell := min(segSteps-1, int((h.tick-start)/grid))
				key := cellKey{h.drumName, cell}
				counts[key]++
				if h.vel > loudest[key] {
					loudest[key] = h.vel
				}
			}
			if len(counts) == 0 {
				continue
			}
			rows := map[string][]string{}
			for key, count := range counts {
				if rows[key.drum] == nil {
					rows[key.drum] = make([]string, segSteps)
					for i := range rows[key.drum] {
						rows[key.drum][i] = "."
					}
				}
				token := playedDrumHitToken(loudest[key])
				if count >= 2 {
					n := count
					if n > 8 {
						segMerged += n - 8
						n = 8
					}
					token += fmt.Sprintf("*%d", n)
				}
				rows[key.drum][key.cell] = token
			}
			var lines []string
			for _, name := range drum.Names {
				if rows[name] != nil {
					lines = append(lines, name+": "+strings.Join(rows[name], " "))
				}
			}
			body := strings.Join(lines, "\n ")
			patternID, ok := pool[body]
			if !ok {
				if len(pool) >= 16 && pi+1 < len(plans) {
					overflow = true
					break
				}
				patternID = fmt.Sprintf("%s-seg-%d", lane.id, len(pool)+1)
				pool[body] = patternID
				fmt.Fprintf(&segOut, "pattern %s drums {\n step = %d/3840\n %s\n}\n", patternID, grid, body)
			}
			placeID := fmt.Sprintf("%s-place-%d", lane.id, len(segPlaces)+1)
			segPlaces = append(segPlaces, fmt.Sprintf("place %s %s %s { at = %dticks length = %dticks }", placeID, lane.id, patternID, start, end-start))
		}
		if overflow {
			continue
		}
		out.WriteString(segOut.String())
		*places = append(*places, segPlaces...)
		report.MergedHits += segMerged
		return
	}
}

func importPlayedSource(file File, options ImportOptions) ([]byte, ImportReport, error) {
	var report ImportReport
	report.Timing = "played"
	fail := func(message string) ([]byte, ImportReport, error) {
		return nil, report, fmt.Errorf("MIDI import: %s", message)
	}
	prepared := file
	needPrepare := false
	for _, track := range file.Tracks {
		if len(track.Groups) > 0 {
			needPrepare = true
		}
		for _, n := range track.Notes {
			if n.Gesture != nil {
				needPrepare = true
			}
		}
	}
	if needPrepare {
		var err error
		prepared, err = prepareGestureMIDI(file)
		if err != nil {
			return nil, report, err
		}
	}
	if prepared.PPQ == 0 || prepared.PPQ > 32767 || prepared.Format > 1 {
		return fail("requires type 0 or 1 with PPQ timing")
	}
	meterMap, meterText, err := importMeter(prepared)
	if err != nil {
		return nil, report, err
	}
	report.Meter = meterText
	barTicks := meterMap.BarTicks(0)
	if barTicks <= 0 {
		return fail("invalid meter")
	}
	tempoEvents, err := importTempoEvents(prepared)
	if err != nil {
		return nil, report, err
	}
	bpm := int64(60000)
	{
		micros := uint32(500000)
		for _, e := range tempoEvents {
			if e.tick == 0 {
				micros = e.micros
			}
		}
		m, err := importMilliBPM(micros, 0)
		if err != nil {
			return nil, report, err
		}
		bpm = m
	}
	b := &playedBuilder{laneByKey: map[string]int{}}
	// Tempo map in 960-PPQ ticks for vibrato extraction.
	{
		seen := map[int64]uint32{}
		var ticks []int64
		for _, e := range tempoEvents {
			t := playedScale(e.tick, prepared.PPQ)
			if _, ok := seen[t]; !ok {
				ticks = append(ticks, t)
			}
			seen[t] = e.micros
		}
		sort.Slice(ticks, func(i, j int) bool { return ticks[i] < ticks[j] })
		initial := prepared.TempoMicros
		if initial == 0 {
			initial = 500000
		}
		if len(ticks) == 0 || ticks[0] != 0 {
			b.tempos = append(b.tempos, playedTempoPoint{tick: 0, micros: float64(initial)})
		}
		for _, t := range ticks {
			b.tempos = append(b.tempos, playedTempoPoint{tick: t, micros: float64(seen[t])})
		}
	}
	logicals := playedLogicals(prepared)
	maxEnd := int64(0)
	for _, tr := range prepared.Tracks {
		maxEnd = max(maxEnd, playedScale(tr.EndTick, prepared.PPQ))
		for _, raw := range tr.Notes {
			maxEnd = max(maxEnd, max(playedScale(raw.Tick+raw.Dur, prepared.PPQ), playedScale(raw.Tick, prepared.PPQ)+1))
		}
	}
	for li, logical := range logicals {
		r := &playedReplay{b: b, file: prepared, logical: logical, logicalIx: li, ppq: prepared.PPQ, zoneRngLo: 48, zoneRngUp: 48, masterGroups: map[uint8]*playedGroupData{}, chanGroups: map[uint8]*playedGroupData{}}
		for ch := uint8(0); ch < 16; ch++ {
			r.state[ch].timbre = .5
			r.rangeSt[ch] = 2
			r.coarse[ch] = 2
			r.rpnMSB[ch] = -1
			r.rpnLSB[ch] = -1
			r.poly[ch] = map[uint8]float64{}
		}
		order := 0
		hasMaster0, hasMaster15 := false, false
		noteChans := map[uint8]bool{}
		for _, ci := range logical.chunks {
			tr := prepared.Tracks[ci]
			maxEnd = max(maxEnd, playedScale(tr.EndTick, prepared.PPQ))
			for _, ev := range tr.Events {
				switch ev.Status & 0xf0 {
				case 0xe0, 0xd0:
					if ev.Status&0x0f == 0 {
						hasMaster0 = true
					}
					if ev.Status&0x0f == 15 {
						hasMaster15 = true
					}
				case 0xb0:
					if ev.Data1 == 74 {
						if ev.Status&0x0f == 0 {
							hasMaster0 = true
						}
						if ev.Status&0x0f == 15 {
							hasMaster15 = true
						}
					}
				}
			}
			for _, raw := range tr.Notes {
				noteChans[raw.Chan] = true
				if raw.Vel < 1 || raw.Vel > 127 || raw.Chan > 15 || raw.Tick < 0 || raw.Dur < 1 {
					return fail("note pitch, velocity or interval is outside score limits")
				}
				tick := playedScale(raw.Tick, prepared.PPQ)
				end := playedScale(raw.Tick+raw.Dur, prepared.PPQ)
				if end <= tick {
					end = tick + 1
				}
				n := &playedNote{tick: tick, end: end, origEnd: end, pitch: raw.Note, vel: raw.Vel, ch: raw.Chan, memberChan: -1, lane: -1, order: order, chunk: ci}
				order++
				r.notes = append(r.notes, n)
				maxEnd = max(maxEnd, end)
			}
		}
		r.trackEnd = maxEnd
		if logical.spill {
			r.zoneLoCount = 15
		}
		// Infer a zone when master controls are played over member notes but
		// no RPN announced it.
		if r.zoneLoCount == 0 && r.zoneUpCount == 0 {
			memberNotes := false
			for ch := range noteChans {
				if ch >= 1 && ch <= 14 {
					memberNotes = true
				}
			}
			if memberNotes && hasMaster0 && !noteChans[0] {
				r.zoneLoCount = 15
			}
			if memberNotes && hasMaster15 && !noteChans[15] {
				r.zoneUpCount = 14
			}
		}
		r.run()
		if b.err != nil {
			return nil, report, b.err
		}
		for _, n := range r.notes {
			b.notes++
			if n.end > n.origEnd {
				report.SustainedNotes++
			}
			maxEnd = max(maxEnd, n.end)
		}
	}
	if b.notes == 0 {
		return fail("file contains no notes")
	}
	report.Notes = b.notes
	bars := int((maxEnd + barTicks - 1) / barTicks)
	if bars < 1 {
		bars = 1
	}
	if bars > 256 {
		return fail("song exceeds 256 bars")
	}
	report.Bars = bars
	totalTicks := int64(bars) * barTicks
	plan := importPlan{meterMap: meterMap, meterText: meterText, tempoAt: map[int]int64{}}
	if err := importPlanTempo(prepared, tempoEvents, &bpm, options, &plan, &report); err != nil {
		return nil, report, err
	}
	droppedTotal := b.dropped.Controller + b.dropped.Program + b.dropped.PitchBend + b.dropped.Pressure
	if droppedTotal > 0 && !options.DropControllers {
		return fail(fmt.Sprintf("the file has %d unrecognized controller/program events that the score cannot hold without loss; pass --drop-controllers to import the notes without them, or keep the source MIDI", droppedTotal))
	}
	if droppedTotal > 0 {
		report.Dropped = b.dropped
	}
	b.resolveOverlaps()
	for _, lane := range b.lanes {
		for _, n := range lane.notes {
			playedCleanupNote(n)
		}
	}
	for _, g := range b.groupsAll {
		playedCleanupGroup(g)
	}
	// Prune bindings to groups that turned out neutral, and count gifts.
	emittedGroups := map[*playedGroupData]bool{}
	for _, lane := range b.lanes {
		var keptGroups []*playedGroupData
		for _, g := range lane.groups {
			if g.nonNeutral && len(g.points) > 0 {
				keptGroups = append(keptGroups, g)
				emittedGroups[g] = true
			}
		}
		lane.groups = keptGroups
	}
	for _, lane := range b.lanes {
		for _, n := range lane.notes {
			for g := range n.bound {
				if !emittedGroups[g] {
					delete(n.bound, g)
				}
			}
		}
	}
	for _, lane := range b.lanes {
		for _, n := range lane.notes {
			b.extractVibrato(n)
		}
	}
	b.thinDense()
	for _, lane := range b.lanes {
		if lane.drums {
			continue
		}
		for _, n := range lane.notes {
			if len(n.expressions) > 0 || len(n.bound) > 0 {
				report.PreservedGestures++
			}
			if n.pitch < 21 || n.pitch > 108 || len(n.expressions) > 0 || len(n.bound) > 0 {
				lane.synth = true
			}
		}
	}
	report.PreservedGroups = len(emittedGroups)
	report.Tracks = len(b.lanes)
	b.assignIDs()
	keySig := playedKeySignature(prepared)
	report.KeySignature = keySig
	markers := playedMarkers(prepared, totalTicks)
	report.Markers = len(markers)

	var out strings.Builder
	fmt.Fprintf(&out, "cicada 2\ntitle %q\ntempo %s\n", importTitle(prepared), playedBPM(bpm))
	if meterText != "4/4" {
		fmt.Fprintf(&out, "meter %s\n", meterText)
	}
	if keySig != "" {
		fmt.Fprintf(&out, "key %s\n", keySig)
	}
	synthID := "imported-synth"
	anySynth := false
	for _, lane := range b.lanes {
		if lane.synth {
			anySynth = true
		}
	}
	if anySynth {
		for n := 2; ; n++ {
			conflict := false
			for _, lane := range b.lanes {
				if lane.id == synthID {
					conflict = true
				}
			}
			if !conflict {
				break
			}
			synthID = fmt.Sprintf("imported-synth-%d", n)
		}
		fmt.Fprintf(&out, "instrument %s { voice poly { out = sine(pitch) * env(gate, 300ms) * velocity * (0.2 + pressure * 0.1 + timbre * 0.1) } }\n", synthID)
	}
	for _, lane := range b.lanes {
		kind := "piano"
		if lane.drums {
			kind = "drums"
		} else if lane.synth {
			kind = synthID
		}
		fmt.Fprintf(&out, "track %s %s {}\n", lane.id, kind)
	}
	var places []string
	var placeIDs []string
	for _, lane := range b.lanes {
		if lane.drums {
			b.emitDrumLane(&out, lane, totalTicks, barTicks, &places, &report)
		} else {
			b.emitMelodicLane(&out, lane, totalTicks, barTicks, &placeIDs, &places)
		}
	}
	out.WriteString("arrange {\n")
	fmt.Fprintf(&out, "  tempo @1.1.1 %s\n", playedBPM(bpm))
	var tempoBars []int
	for bar := range plan.tempoAt {
		tempoBars = append(tempoBars, bar)
	}
	sort.Ints(tempoBars)
	for _, bar := range tempoBars {
		fmt.Fprintf(&out, "  tempo @%d.1.1 %s\n", bar+1, playedBPM(plan.tempoAt[bar]))
	}
	for _, p := range places {
		fmt.Fprintf(&out, "  %s\n", p)
	}
	for _, m := range markers {
		fmt.Fprintf(&out, "  marker %s { at = %dticks }\n", m.id, m.tick)
	}
	out.WriteString("}\n")

	source := []byte(out.String())
	score, ds := notation.Parse(source)
	if score == nil || importErrors(ds) {
		return fail(fmt.Sprintf("played import produced an invalid score: %s", ds))
	}
	p, ds := project.FromScore(score)
	if p == nil {
		return fail(fmt.Sprintf("played import produced an invalid project: %s", ds))
	}
	cfg, err := project.CompileEngine(p, 48000, 128)
	if err != nil {
		return fail(fmt.Sprintf("played import does not compile: %v", err))
	}
	if _, err := engine.New(cfg); err != nil {
		return fail(fmt.Sprintf("played import does not build an engine: %v", err))
	}
	document, err := notation.ParseDocument(source)
	if err != nil {
		return nil, report, err
	}
	formatted, err := notation.Format(document)
	if err != nil {
		return nil, report, err
	}
	return formatted, report, nil
}
