package render

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/mix"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

type VerifyStemsOptions struct {
	ResidualMaxDB float64
}

type VerifyStemsReport struct {
	Files          int
	Frames         int64
	SampleRate     int
	Bars           int
	From           int
	MusicResidual  float64
	SFXResidual    float64
	ResidualPeakDB float64
}

// VerifyStems checks float WAV containers, alignment, and the pre-compressor
// bus equations. The master is checked for a valid container and finite data;
// its nonlinear processing means it is not compared to a stem sum.
func VerifyStems(score *notation.Score, dir string, opts VerifyStemsOptions) (VerifyStemsReport, error) {
	var report VerifyStemsReport
	if math.IsNaN(opts.ResidualMaxDB) || math.IsInf(opts.ResidualMaxDB, 0) {
		return report, fmt.Errorf("invalid residual maximum")
	}
	if opts.ResidualMaxDB == 0 {
		opts.ResidualMaxDB = -80
	}
	manifestData, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return report, err
	}
	var manifest stemManifest
	if len(manifestData) > 8192 || json.Unmarshal(manifestData, &manifest) != nil ||
		(manifest.Version != 1 && manifest.Version != 2) ||
		(manifest.Version == 1 && (manifest.From < 0 || manifest.From > 255)) ||
		(manifest.Version == 2 && (manifest.From < 1 || manifest.From > 256)) || len(manifest.Tracks) < 1 || len(manifest.Tracks) > engine.MaxTracks {
		return report, fmt.Errorf("invalid stem manifest")
	}
	if len(manifest.Selected) > 0 {
		return report, fmt.Errorf("stem set holds only the tracks chosen with --tracks (%s) and no return or bus stems; verify-stems needs a full set", strings.Join(manifest.Selected, ", "))
	}
	if manifest.Export != nil {
		return report, fmt.Errorf("stem set was written with an export target (%s): its master stem carries a delivery gain, so it is not the sum of the other stems; verify-stems needs a set written without --export, --loudness or --true-peak-max", exportLabel(manifest.Export))
	}
	if manifest.Bits != 0 {
		return report, fmt.Errorf("stem set is %d-bit PCM; verify-stems needs float32 stems (--bits 32)", manifest.Bits)
	}
	from := manifest.From
	if manifest.Version == 2 {
		from--
	}
	if len(manifest.GroupBuses) > engine.MaxGroupBuses {
		return report, fmt.Errorf("invalid stem manifest group buses")
	}
	groupBusByID := map[string]int{}
	groupBusMix := make([]mix.Track, len(manifest.GroupBuses))
	for i, gb := range manifest.GroupBuses {
		if gb.ID == "" || gb.ID == "." || gb.ID == ".." || filepath.Base(gb.ID) != gb.ID || gb.ID == "music" || gb.ID == "sfx" {
			return report, fmt.Errorf("invalid stem manifest group bus")
		}
		if _, dup := groupBusByID[gb.ID]; dup {
			return report, fmt.Errorf("duplicate stem manifest group bus")
		}
		groupBusByID[gb.ID] = i
		groupBusMix[i] = mix.NewTrack(gb.GainDB, gb.Pan, gb.Off)
	}
	for _, gb := range manifest.GroupBuses {
		if gb.Out != "music" && gb.Out != "master" {
			if targetIdx, ok := groupBusByID[gb.Out]; !ok || manifest.GroupBuses[targetIdx].ID == gb.ID {
				return report, fmt.Errorf("invalid stem manifest group bus")
			}
		}
	}
	busOrder, err := sortManifestGroupBuses(manifest.GroupBuses, groupBusByID)
	if err != nil {
		return report, err
	}
	seen := map[string]bool{}
	for _, track := range manifest.Tracks {
		_, isGroup := groupBusByID[track.Bus]
		if track.ID == "" || track.ID == "." || track.ID == ".." || filepath.Base(track.ID) != track.ID || seen[track.ID] ||
			(track.Bus != "music" && track.Bus != "sfx" && !isGroup) {
			return report, fmt.Errorf("invalid stem manifest track")
		}
		seen[track.ID] = true
	}
	songBars := 256
	var songChanges []project.TempoChange
	var scoreMilli int
	if score != nil {
		p, diagnostics := project.FromScore(score)
		if p == nil {
			for _, diagnostic := range diagnostics {
				if diagnostic.Severity == "error" {
					return report, fmt.Errorf("%s: %s", diagnostic.Code, diagnostic.Message)
				}
			}
			return report, fmt.Errorf("score cannot compile to a Cicada project")
		}
		if len(p.Tracks) != len(manifest.Tracks) {
			return report, fmt.Errorf("stem manifest differs from score")
		}
		for i, track := range p.Tracks {
			if track.ID != manifest.Tracks[i].ID || track.Mixer.Bus != manifest.Tracks[i].Bus {
				return report, fmt.Errorf("stem manifest differs from score")
			}
		}
		events, err := project.CompileSchedule(p)
		if err != nil {
			return report, err
		}
		var end int64
		for _, v := range events {
			end = max(end, v.Tick, v.EndTick)
		}
		songBars = int(p.MeterMap().BarsUntil(end))
		songChanges, scoreMilli = project.SongTempoChanges(p), p.TempoMilli
	}
	seenExtra := map[string]bool{}
	for _, extra := range manifest.ExtraReturns {
		if extra == "" || filepath.Base(extra) != extra || !strings.HasPrefix(extra, "return-") || !strings.HasSuffix(extra, ".wav") || extra == "return-a.wav" || extra == "return-b.wav" || seenExtra[extra] {
			return report, fmt.Errorf("invalid stem manifest extra return")
		}
		seenExtra[extra] = true
	}
	names := make([]string, 0, len(manifest.Tracks)+5+len(manifest.ExtraReturns)+len(manifest.GroupBuses))
	for index, track := range manifest.Tracks {
		names = append(names, fmt.Sprintf("%02d-%s.wav", index+1, track.ID))
	}
	names = append(names, "return-a.wav", "return-b.wav")
	names = append(names, manifest.ExtraReturns...)
	for _, gb := range manifest.GroupBuses {
		names = append(names, "bus-"+gb.ID+".wav")
	}
	names = append(names, "music.wav", "sfx.wav", "master.wav")
	files := make([]*os.File, 0, len(names))
	defer func() {
		for _, file := range files {
			file.Close()
		}
	}()
	readers := make([]*bufio.Reader, 0, len(names))
	var reference [3]uint32 // sample rate, frames, bars
	var timing [2]uint32    // tempo milli, tail frames
	var referenceChanges []project.TempoChange
	for i, name := range names {
		file, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return report, err
		}
		files = append(files, file)
		info, err := file.Stat()
		if err != nil {
			return report, err
		}
		var header [44]byte
		if _, err := io.ReadFull(file, header[:]); err != nil {
			return report, fmt.Errorf("%s: %w", name, err)
		}
		get16 := func(offset int) uint16 { return binary.LittleEndian.Uint16(header[offset : offset+2]) }
		get32 := func(offset int) uint32 { return binary.LittleEndian.Uint32(header[offset : offset+4]) }
		dataBytes := get32(40)
		if string(header[:4]) != "RIFF" || string(header[8:12]) != "WAVE" || string(header[12:16]) != "fmt " || string(header[36:40]) != "data" ||
			get32(4) != uint32(info.Size()-8) || get32(16) != 16 || get16(20) != 3 || get16(22) != 2 ||
			get32(28) != get32(24)*8 || get16(32) != 8 || get16(34) != 32 || dataBytes%8 != 0 {
			return report, fmt.Errorf("%s: invalid stereo float32 WAV", name)
		}
		stemTiming, err := readWAVTiming(file, 44+int64(dataBytes), info.Size())
		if err != nil {
			return report, fmt.Errorf("%s: %w", name, err)
		}
		current := [3]uint32{get32(24), dataBytes / 8, stemTiming.bars}
		currentTiming := [2]uint32{stemTiming.tempoMilli, stemTiming.tailFrames}
		if i == 0 {
			reference, timing, referenceChanges = current, currentTiming, stemTiming.changes
			if current[0] != 44_100 && current[0] != 48_000 && current[0] != 96_000 || current[2] < 1 || current[2] > 256 || from+int(current[2]) > songBars || score != nil && currentTiming[0] != uint32(score.TempoMilli) || currentTiming[1] > current[0]*10 {
				return report, fmt.Errorf("%s: invalid rate, bars, tempo, or tail", name)
			}
			if score != nil && !sameTempoChanges(stemTiming.changes, project.ExcerptTempoChanges(scoreMilli, songChanges, from, int(current[2]))) {
				return report, fmt.Errorf("%s: tempo steps differ from the score", name)
			}
			if want, err := stemTiming.frames(int(current[0]), from); err != nil || !framesMatch(int64(current[1]), want, from, stemTiming.changes) {
				return report, fmt.Errorf("%s: frame count differs from musical duration", name)
			}
		} else if current != reference || currentTiming != timing || !sameTempoChanges(stemTiming.changes, referenceChanges) {
			return report, fmt.Errorf("%s: stem timing differs", name)
		}
		readers = append(readers, bufio.NewReaderSize(file, 32*1024))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return report, err
	}
	if len(entries) != len(names)+1 {
		return report, fmt.Errorf("stem directory contains %d entries, expected %d", len(entries), len(names)+1)
	}
	report.Files, report.Frames, report.SampleRate, report.Bars, report.From = len(names), int64(reference[1]), int(reference[0]), int(reference[2]), from
	var data [8]byte
	// One slot per stem file: every track plus the two returns and the bus views.
	samples := make([]stemPair, len(names))
	for frame := int64(0); frame < report.Frames; frame++ {
		for i, reader := range readers {
			if _, err := io.ReadFull(reader, data[:]); err != nil {
				return report, fmt.Errorf("%s frame %d: %w", names[i], frame, err)
			}
			left := math.Float32frombits(binary.LittleEndian.Uint32(data[:4]))
			right := math.Float32frombits(binary.LittleEndian.Uint32(data[4:]))
			if math.IsNaN(float64(left)) || math.IsInf(float64(left), 0) || math.IsNaN(float64(right)) || math.IsInf(float64(right), 0) {
				return report, fmt.Errorf("%s frame %d: nonfinite sample", names[i], frame)
			}
			samples[i] = stemPair{left, right}
		}
		var musicL, musicR, sfxL, sfxR float64
		var busSumL, busSumR [engine.MaxGroupBuses]float64
		for i, track := range manifest.Tracks {
			if track.Bus == "sfx" {
				sfxL += float64(samples[i].left)
				sfxR += float64(samples[i].right)
			} else if gbIdx, isGroup := groupBusByID[track.Bus]; isGroup {
				busSumL[gbIdx] += float64(samples[i].left)
				busSumR[gbIdx] += float64(samples[i].right)
			} else {
				musicL += float64(samples[i].left)
				musicR += float64(samples[i].right)
			}
		}
		n := len(manifest.Tracks)
		extra := len(manifest.ExtraReturns)
		buses := len(manifest.GroupBuses)
		musicL += float64(samples[n].left) + float64(samples[n+1].left)
		musicR += float64(samples[n].right) + float64(samples[n+1].right)
		for k := 0; k < extra; k++ {
			musicL += float64(samples[n+2+k].left)
			musicR += float64(samples[n+2+k].right)
		}
		for _, k := range busOrder {
			gb := manifest.GroupBuses[k]
			busSample := samples[n+2+extra+k]
			if !gb.HasInserts && !gb.HasAutomation && !gb.HasSends {
				wantL := float64(busSumL[k] * float64(groupBusMix[k].Left))
				wantR := float64(busSumR[k] * float64(groupBusMix[k].Right))
				report.MusicResidual = max(report.MusicResidual, math.Abs(float64(wantL-float64(busSample.left))), math.Abs(float64(wantR-float64(busSample.right))))
			}
			if parentIdx, isParent := groupBusByID[gb.Out]; isParent {
				busSumL[parentIdx] += float64(busSample.left)
				busSumR[parentIdx] += float64(busSample.right)
			} else if gb.Out == "music" {
				musicL += float64(busSample.left)
				musicR += float64(busSample.right)
			}
		}
		report.MusicResidual = max(report.MusicResidual, math.Abs(musicL-float64(samples[n+2+extra+buses].left)), math.Abs(musicR-float64(samples[n+2+extra+buses].right)))
		report.SFXResidual = max(report.SFXResidual, math.Abs(sfxL-float64(samples[n+3+extra+buses].left)), math.Abs(sfxR-float64(samples[n+3+extra+buses].right)))
	}
	report.ResidualPeakDB = amplitudeDB(max(report.MusicResidual, report.SFXResidual))
	if report.ResidualPeakDB > opts.ResidualMaxDB {
		return report, fmt.Errorf("stem residual %.2f dBFS exceeds %.2f dBFS", report.ResidualPeakDB, opts.ResidualMaxDB)
	}
	return report, nil
}

func sortManifestGroupBuses(buses []stemGroupBus, byID map[string]int) ([]int, error) {
	inDegree := make([]int, len(buses))
	for _, gb := range buses {
		if parent, ok := byID[gb.Out]; ok {
			inDegree[parent]++
		}
	}
	queued := make([]bool, len(buses))
	order := make([]int, 0, len(buses))
	for len(order) < len(buses) {
		picked := -1
		for i := range buses {
			if !queued[i] && inDegree[i] == 0 {
				picked = i
				break
			}
		}
		if picked < 0 {
			return nil, fmt.Errorf("invalid stem manifest group bus cycle")
		}
		queued[picked] = true
		order = append(order, picked)
		if parent, ok := byID[buses[picked].Out]; ok {
			inDegree[parent]--
		}
	}
	return order, nil
}

func exportLabel(e *StemExport) string {
	if e.Name != "" {
		return "export " + e.Name
	}
	return "applied gain " + strconv.FormatFloat(e.AppliedGainDB, 'f', 2, 64) + " dB"
}
