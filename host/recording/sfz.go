package recording

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/instrumentpack"
)

var sfzToken = regexp.MustCompile(`<([^<>]+)>|([a-zA-Z_][a-zA-Z_0-9]*)[ \t]*=`)

// BuildSFZ imports a deliberately bounded subset of SFZ into the pinned
// Cicada pack format. Unsupported opcodes are errors so a mapping never
// appears to load with silently dropped articulation.
func BuildSFZ(files fs.FS, filename, name string) (*Pack, error) {
	if !ValidName(name) || !instrumentpack.ValidPath(filename) || !strings.EqualFold(path.Ext(filename), ".sfz") {
		return nil, fmt.Errorf("choose a project SFZ path and a lowercase sound name using letters, digits or underscores")
	}
	data, err := readSFZFile(files, filename, 2<<20)
	if err != nil {
		return nil, err
	}
	regions, prefix, err := parseSFZ(string(data))
	if err != nil {
		return nil, err
	}
	pack := &Pack{Manifest: newManifest(name, "Imported SFZ sample mapping"), Files: map[string][]byte{}}
	assets := map[string]Asset{}
	groups := map[[2]int]int{}
	var resident int64
	for i, region := range regions {
		zone, err := sfzZone(region)
		if err != nil {
			return nil, fmt.Errorf("SFZ region %d: %w", i+1, err)
		}
		samplePath := strings.ReplaceAll(strings.Trim(region["sample"], `"`), "\\", "/")
		if !instrumentpack.ValidPath(samplePath) || !strings.EqualFold(path.Ext(samplePath), ".wav") {
			return nil, fmt.Errorf("SFZ region %d needs a relative WAV sample path", i+1)
		}
		samplePath = path.Join(path.Dir(filename), prefix, samplePath)
		asset, found := assets[samplePath]
		if !found {
			wav, err := readSFZFile(files, samplePath, instrumentpack.MaxPCMBytes)
			if err != nil {
				return nil, err
			}
			header, err := audioasset.ReadWAVHeader(bytes.NewReader(wav))
			if err != nil {
				return nil, fmt.Errorf("SFZ sample %s: %w", samplePath, err)
			}
			resident += header.Frames * int64(header.Channels) * 4
			if resident > instrumentpack.MaxPCMBytes {
				return nil, fmt.Errorf("SFZ samples exceed the %d MiB pack limit", instrumentpack.MaxPCMBytes>>20)
			}
			var encoded bytes.Buffer
			gzipWriter := gzip.NewWriter(&encoded)
			_, writeErr := gzipWriter.Write(wav)
			if closeErr := gzipWriter.Close(); writeErr != nil || closeErr != nil {
				return nil, fmt.Errorf("compress SFZ sample %s: %v %v", samplePath, writeErr, closeErr)
			}
			id := fmt.Sprintf("sample_%04d", len(assets)+1)
			digest := Digest(wav)
			asset = Asset{ID: id, Path: id + ".wav.gz", SHA256: Digest(encoded.Bytes()), Bytes: int64(encoded.Len()),
				WAVSHA256: digest, WAVBytes: int64(len(wav)), Frames: int(header.Frames), Channels: header.Channels, Rate: header.RateHz,
				SourceSHA256: digest, License: "user recording"}
			assets[samplePath] = asset
			pack.Files[asset.Path] = encoded.Bytes()
			pack.Manifest.Assets = append(pack.Manifest.Assets, asset)
		}
		if zone.End == 0 {
			zone.End = asset.Frames
		}
		key := [2]int{zone.KeyLow, zone.KeyHigh}
		if groups[key] == 0 {
			groups[key] = len(groups) + 1
		}
		zone.Group = groups[key]
		zone.Asset = asset.ID
		pack.Manifest.Zones = append(pack.Manifest.Zones, zone)
	}
	manifest, err := json.MarshalIndent(pack.Manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	manifest = append(manifest, '\n')
	if _, err = instrumentpack.DecodeManifest(manifest); err != nil {
		return nil, err
	}
	pack.Files["manifest.json"] = manifest
	pack.Pin = Digest(manifest)
	return pack, nil
}

func readSFZFile(files fs.FS, name string, limit int64) ([]byte, error) {
	f, err := files.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open SFZ input %s: %w", name, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("SFZ input %s needs a regular file under %d bytes", name, limit)
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, fmt.Errorf("cannot read SFZ input %s within the size limit", name)
	}
	return body, nil
}

func parseSFZ(data string) ([]map[string]string, string, error) {
	var source strings.Builder
	for line := range strings.SplitSeq(strings.TrimPrefix(data, "\ufeff"), "\n") {
		text, _, _ := strings.Cut(line, "//")
		if strings.HasPrefix(strings.TrimSpace(text), "#") {
			return nil, "", fmt.Errorf("SFZ directives such as #include and #define are unsupported")
		}
		source.WriteString(text)
		source.WriteByte('\n')
	}
	text := source.String()
	tokens := sfzToken.FindAllStringSubmatchIndex(text, -1)
	if len(tokens) == 0 || strings.TrimSpace(text[:tokens[0][0]]) != "" {
		return nil, "", fmt.Errorf("expected an SFZ header")
	}
	global, group := map[string]string{}, map[string]string{}
	var current map[string]string
	var regions []map[string]string
	header, prefix := "", ""
	for i, token := range tokens {
		end := len(text)
		if i+1 < len(tokens) {
			end = tokens[i+1][0]
		}
		value := strings.TrimSpace(text[token[1]:end])
		if token[2] >= 0 {
			header = strings.TrimSpace(text[token[2]:token[3]])
			if value != "" {
				return nil, "", fmt.Errorf("unexpected text after <%s>", header)
			}
			switch header {
			case "control":
			case "global":
				global, group = map[string]string{}, map[string]string{}
				current = global
			case "group":
				group = sfzCopy(global)
				current = group
			case "region":
				current = sfzCopy(global)
				for k, v := range group {
					current[k] = v
				}
				regions = append(regions, current)
			default:
				return nil, "", fmt.Errorf("SFZ header <%s> is unsupported", header)
			}
			continue
		}
		opcode := text[token[4]:token[5]]
		if header == "control" && opcode == "default_path" {
			prefix = strings.TrimSuffix(strings.ReplaceAll(strings.Trim(value, `"`), "\\", "/"), "/")
			if !instrumentpack.ValidPath(prefix) {
				return nil, "", fmt.Errorf("SFZ default_path must be relative within the sample folder")
			}
			continue
		}
		switch opcode {
		case "sample", "key", "lokey", "hikey", "pitch_keycenter", "lovel", "hivel", "seq_length", "seq_position",
			"trigger", "loop_mode", "loop_start", "loop_end", "offset", "end", "tune", "group", "off_by", "off_mode":
		default:
			return nil, "", fmt.Errorf("SFZ opcode %s is unsupported", opcode)
		}
		if current == nil || header == "control" || value == "" {
			return nil, "", fmt.Errorf("SFZ opcode %s needs a value inside a sample mapping", opcode)
		}
		current[opcode] = value
	}
	if len(regions) == 0 || len(regions) > 4096 {
		return nil, "", fmt.Errorf("an SFZ pack needs 1 to 4096 regions")
	}
	return regions, prefix, nil
}

func sfzCopy(fields map[string]string) map[string]string {
	copy := make(map[string]string, len(fields))
	for k, v := range fields {
		copy[k] = v
	}
	return copy
}

func sfzKey(value string) (int, error) {
	if n, err := strconv.Atoi(value); err == nil && n >= 0 && n <= 127 {
		return n, nil
	}
	name := strings.ToLower(value)
	if len(name) >= 2 && name[0] >= 'a' && name[0] <= 'g' {
		base := [...]int{9, 11, 0, 2, 4, 5, 7}[name[0]-'a']
		tail := name[1:]
		if strings.HasPrefix(tail, "#") {
			base++
			tail = tail[1:]
		} else if strings.HasPrefix(tail, "b") {
			base--
			tail = tail[1:]
		}
		octave, err := strconv.Atoi(tail)
		if n := (octave+1)*12 + base; err == nil && octave >= -1 && octave <= 9 && n >= 0 && n <= 127 {
			return n, nil
		}
	}
	return 0, fmt.Errorf("%s is outside the SFZ MIDI key range", value)
}

func sfzZone(region map[string]string) (Zone, error) {
	z := Zone{Gain: 1, Root: 60, KeyHigh: 127, VelocityLow: 1, VelocityHigh: 127, Count: 1, Position: 1}
	if v := region["key"]; v != "" {
		n, err := sfzKey(v)
		if err != nil {
			return z, err
		}
		z.Root, z.KeyLow, z.KeyHigh = n, n, n
	}
	for _, key := range []struct {
		name  string
		value *int
	}{{"lokey", &z.KeyLow}, {"hikey", &z.KeyHigh}, {"pitch_keycenter", &z.Root}} {
		if v := region[key.name]; v != "" {
			n, err := sfzKey(v)
			if err != nil {
				return z, err
			}
			*key.value = n
		}
	}
	tune := 0
	for _, field := range []struct {
		name     string
		value    *int
		min, max int
	}{
		{"lovel", &z.VelocityLow, 0, 127}, {"hivel", &z.VelocityHigh, 1, 127}, {"seq_length", &z.Count, 1, 32}, {"seq_position", &z.Position, 1, 32},
		{"offset", &z.Start, 0, 8 << 20}, {"end", &z.End, 0, 8<<20 - 1}, {"loop_start", &z.LoopStart, 0, 8 << 20}, {"loop_end", &z.LoopEnd, 0, 8<<20 - 1}, {"tune", &tune, -100, 100},
	} {
		if v := region[field.name]; v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < field.min || n > field.max {
				return z, fmt.Errorf("%s must be an integer from %d to %d", field.name, field.min, field.max)
			}
			*field.value = n
		}
	}
	z.TuneCents = float64(tune)
	z.VelocityLow = max(1, z.VelocityLow)
	z.Layer = (z.VelocityLow + z.VelocityHigh) / 2
	z.Position--
	if region["end"] != "" {
		z.End++ // SFZ's end frame is inclusive.
	}
	switch region["trigger"] {
	case "", "attack":
	case "release":
		z.Release = true
	default:
		return z, fmt.Errorf("unsupported SFZ trigger %s", region["trigger"])
	}
	switch region["loop_mode"] {
	case "", "no_loop":
	case "one_shot":
		z.OneShot = true
	case "loop_continuous":
		if region["loop_start"] == "" || region["loop_end"] == "" || z.LoopEnd <= z.LoopStart {
			return z, fmt.Errorf("loop_continuous requires explicit loop_start and loop_end")
		}
		z.Loop, z.LoopEnd = true, z.LoopEnd+1
	default:
		return z, fmt.Errorf("unsupported SFZ loop mode %s", region["loop_mode"])
	}
	if !z.Loop {
		z.LoopStart, z.LoopEnd = 0, 0
	}
	// Choke opcodes. SFZ `group` names the choke group a region belongs to;
	// as a sustain member (ChokeSustain) its hits ring until a dedicated
	// choke zone in the same group cuts them, which is how an open hi-hat
	// rings until the closed one plays. `off_by` names the group this region
	// cuts: it becomes the zone's ChokeGroup with ChokeSustain false, so a
	// closed hi-hat (group=1) or a self-choking cymbal (group=N off_by=N)
	// damps the older sustain zones of that group. Group 0 is the sampler's
	// "no choke group" and is accepted as an explicit no-op. `off_mode`
	// (fast, normal or slow) describes how quickly the cut happens; the
	// sampler zone carries no choke-fade field, so the mode is validated
	// and the cut is the instrument's immediate choke for every mode.
	{
		group, offBy := 0, 0
		for _, field := range []struct {
			name  string
			value *int
		}{{"group", &group}, {"off_by", &offBy}} {
			if v := region[field.name]; v != "" {
				n, err := strconv.Atoi(v)
				if err != nil || n < 0 || n > 255 {
					return z, fmt.Errorf("%s must be an integer from 0 to 255", field.name)
				}
				*field.value = n
			}
		}
		switch region["off_mode"] {
		case "":
		case "fast", "normal", "slow":
			if _, hasOffBy := region["off_by"]; !hasOffBy {
				return z, fmt.Errorf("off_mode needs off_by to name the group this region cuts")
			}
		default:
			return z, fmt.Errorf("unsupported SFZ off_mode %s", region["off_mode"])
		}
		switch {
		case offBy > 0:
			z.ChokeGroup, z.ChokeSustain = offBy, false
		case group > 0:
			z.ChokeGroup, z.ChokeSustain = group, true
		}
	}
	return z, nil
}
