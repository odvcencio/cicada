package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/voice/sample"
)

// OpusSampleBankFormat names the Opus-backed bank.json format expected by browser hosts.
const OpusSampleBankFormat = "cicada.sample-bank/1"

// OpusBank is bank.json for an Opus-encoded browser band bank.
type OpusBank struct {
	Format string           `json:"format"`
	Codec  string           `json:"codec"`
	Rate   int              `json:"rate"`
	Assets []OpusBankAsset  `json:"assets"`
}

// OpusBankAsset is one Opus-encoded recording keyed by its 16-hex-digit image asset ID.
type OpusBankAsset struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Bytes    int64  `json:"bytes"`
	Frames   int    `json:"frames"`
	Channels int    `json:"channels"`
}

type opusBankOptions struct {
	loopSeconds float64
	loudLayer   bool
}

type derivedOpusAsset struct {
	id  uint64
	pcm []float32
}

func runOpusBank(packsDir, out string, rate, taps, kbps int, ffmpeg string, opts opusBankOptions) error {
	if !sample.ValidFilterTaps(taps) {
		return fmt.Errorf("invalid filter taps %d: want 0, 48, or 32", taps)
	}
	entries, err := os.ReadDir(packsDir)
	if err != nil {
		return err
	}
	bankDir := filepath.Join(out, "bank")
	if err := os.MkdirAll(filepath.Join(bankDir, "samples"), 0o755); err != nil {
		return err
	}
	bank := OpusBank{Format: OpusSampleBankFormat, Codec: "opus", Rate: rate}
	seen := map[string]bool{}
	var totalFrames, totalBytes int
	worst := math.Inf(1)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if _, err := os.Stat(filepath.Join(packsDir, name, "manifest.json")); err != nil {
			continue
		}
		dest := filepath.Join(out, "packs", name)
		if err := deriveOpusPack(filepath.Join(packsDir, name), dest, rate, taps, opts); err != nil {
			return fmt.Errorf("pack %s: %w", name, err)
		}
		ids, err := opusImageIDs(dest, rate)
		if err != nil {
			return fmt.Errorf("pack %s: %w", name, err)
		}
		for _, a := range ids {
			hexID := fmt.Sprintf("%016x", a.id)
			if seen[hexID] {
				continue
			}
			seen[hexID] = true
			file := filepath.Join(bankDir, "samples", hexID+".opus")
			data, snr, err := encodeOpusBankAsset(ffmpeg, a.pcm, rate, kbps, file)
			if err != nil {
				return fmt.Errorf("pack %s asset %s: %w", name, hexID, err)
			}
			worst = math.Min(worst, snr)
			sum := sha256.Sum256(data)
			bank.Assets = append(bank.Assets, OpusBankAsset{
				ID:       hexID,
				Path:     "samples/" + hexID + ".opus",
				SHA256:   hex.EncodeToString(sum[:]),
				Bytes:    int64(len(data)),
				Frames:   len(a.pcm),
				Channels: 1,
			})
			totalFrames += len(a.pcm)
			totalBytes += len(data)
		}
	}
	sort.Slice(bank.Assets, func(i, j int) bool { return bank.Assets[i].ID < bank.Assets[j].ID })
	data, err := json.MarshalIndent(bank, "", " ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(bankDir, "bank.json"), append(data, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("bank: %d assets, %.1f s of audio, %d bytes of Opus at %d kb/s (%.2f MiB), worst decoded SNR %.1f dB\n",
		len(bank.Assets), float64(totalFrames)/float64(rate), totalBytes, kbps, float64(totalBytes)/(1<<20), worst)
	return nil
}

func opusImageIDs(dir string, rate int) ([]derivedOpusAsset, error) {
	pack, err := instrumentpack.Open(dir, "manifest.json", "")
	if err != nil {
		return nil, err
	}
	prepared, err := pack.Decode(rate)
	if err != nil {
		return nil, err
	}
	var out []derivedOpusAsset
	have := map[uint64]bool{}
	for _, z := range prepared.Zones {
		id := kernelimage.AssetID(z.Region.Left, z.Region.Right)
		if !have[id] {
			have[id] = true
			out = append(out, derivedOpusAsset{id: id, pcm: z.Region.Left})
		}
	}
	return out, nil
}

func deriveOpusPack(src, dest string, rate, taps int, opts opusBankOptions) error {
	pack, err := instrumentpack.Open(src, "manifest.json", "")
	if err != nil {
		return err
	}
	prepared, err := pack.DecodeUnadmitted()
	if err != nil {
		return err
	}
	m := pack.Manifest()
	pcm := map[string][]float32{}
	for i, z := range m.Zones {
		if _, ok := pcm[z.Asset]; !ok {
			if len(prepared.Zones[i].Region.Right) > 0 {
				return fmt.Errorf("asset %s is stereo; a band bank is mono", z.Asset)
			}
			pcm[z.Asset] = prepared.Zones[i].Region.Left
		}
	}
	m.Zones = shapeOpusZones(m.Zones, pcm, m.Assets, opts)
	played := map[string]bool{}
	for _, z := range m.Zones {
		played[z.Asset] = true
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dest, "samples"), 0o755); err != nil {
		return err
	}
	derivedID := map[string]string{}
	var assets []instrumentpack.Asset
	scale := map[string][2]int{}
	frames := map[string]int{}
	for _, a := range m.Assets {
		x, ok := pcm[a.ID]
		if !ok || !played[a.ID] {
			continue
		}
		y := resampleOpusAudio(x, a.Rate, rate)
		wav := floatWAV24Opus(y, rate)
		var gz bytes.Buffer
		w, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
		_, _ = w.Write(wav)
		_ = w.Close()
		pcmSum := sha256.Sum256(float32BytesOpus(y))
		id := hex.EncodeToString(pcmSum[:10])
		file := "samples/" + id + ".wav.gz"
		if err := os.WriteFile(filepath.Join(dest, file), gz.Bytes(), 0o644); err != nil {
			return err
		}
		gzSum, wavSum := sha256.Sum256(gz.Bytes()), sha256.Sum256(wav)
		na := a
		na.ID, na.Path, na.SHA256, na.Bytes = id, file, hex.EncodeToString(gzSum[:]), int64(gz.Len())
		na.WAVSHA256, na.WAVBytes, na.Encoding, na.PCMHash, na.Scale = hex.EncodeToString(wavSum[:]), int64(len(wav)), "", "", 0
		na.Frames, na.Rate, na.Channels = len(y), rate, 1
		assets = append(assets, na)
		derivedID[a.ID] = id
		scale[a.ID] = [2]int{a.Rate, rate}
		frames[a.ID] = len(y)
	}
	nm := m
	nm.ID = m.ID + "-band"
	nm.Description = m.Description + " Resampled to " + fmt.Sprint(rate) + " Hz for the browser band."
	nm.Config.FilterTaps = taps
	nm.Assets = assets
	nm.Zones = nil
	for _, z := range m.Zones {
		r := scale[z.Asset]
		nz := z
		nz.Asset = derivedID[z.Asset]
		for _, p := range []*int{&nz.Start, &nz.End, &nz.LoopStart, &nz.LoopEnd, &nz.Crossfade} {
			if *p == 0 {
				continue
			}
			*p = min(frames[z.Asset], int((int64(*p)*int64(r[1])+int64(r[0])/2)/int64(r[0])))
		}
		nm.Zones = append(nm.Zones, nz)
	}
	data, err := json.MarshalIndent(nm, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dest, "manifest.json"), append(data, '\n'), 0o644); err != nil {
		return err
	}
	if lic, err := os.ReadFile(filepath.Join(src, "LICENSE.vsco2ce")); err == nil {
		_ = os.WriteFile(filepath.Join(dest, "LICENSE.vsco2ce"), lic, 0o644)
	}
	return nil
}

func shapeOpusZones(zones []instrumentpack.Zone, pcm map[string][]float32, assets []instrumentpack.Asset, opts opusBankOptions) []instrumentpack.Zone {
	rates := map[string]int{}
	for _, a := range assets {
		rates[a.ID] = a.Rate
	}
	looped := false
	for _, z := range zones {
		looped = looped || z.Loop
	}
	if looped && opts.loudLayer {
		type key struct {
			group   int
			release bool
		}
		loudest := map[key]int{}
		for _, z := range zones {
			k := key{z.Group, z.Release}
			loudest[k] = max(loudest[k], z.Layer)
		}
		var kept []instrumentpack.Zone
		for _, z := range zones {
			if z.Layer == loudest[key{z.Group, z.Release}] {
				z.VelocityLow, z.VelocityHigh = 1, 127
				kept = append(kept, z)
			}
		}
		zones = kept
	}
	if opts.loopSeconds > 0 {
		cut := map[string]int{}
		for _, z := range zones {
			if !z.Loop {
				continue
			}
			limit := int(opts.loopSeconds * float64(rates[z.Asset]))
			if z.LoopEnd-z.LoopStart > limit && limit >= 2*z.Crossfade {
				cut[z.Asset] = max(cut[z.Asset], z.LoopStart+limit)
			}
		}
		for i, z := range zones {
			if n, ok := cut[z.Asset]; ok && z.Loop {
				zones[i].LoopEnd = z.LoopStart + (n - z.LoopStart)
				if zones[i].End > n || zones[i].End == 0 {
					zones[i].End = 0
				}
			}
		}
		for asset, n := range cut {
			if n < len(pcm[asset]) {
				pcm[asset] = pcm[asset][:n]
			}
		}
	}
	return zones
}

func float32BytesOpus(x []float32) []byte {
	b := make([]byte, 0, 4*len(x))
	for _, v := range x {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return b
}

func resampleOpusAudio(x []float32, in, out int) []float32 {
	if in == out {
		return append([]float32(nil), x...)
	}
	g := gcdOpus(in, out)
	num, den := out/g, in/g
	n := int(int64(len(x)) * int64(num) / int64(den))
	const half = 64
	const beta = 10.0
	cut := .5 * math.Min(1, float64(out)/float64(in)) * .96
	norm := besselOpus(beta)
	taps := make([][]float64, num)
	for phase := range taps {
		frac := float64(phase) / float64(num)
		row := make([]float64, 2*half)
		var sum float64
		for j := range row {
			t := frac - float64(j-half+1)
			u := t / half
			if u*u >= 1 {
				continue
			}
			w := besselOpus(beta*math.Sqrt(1-float64(u*u))) / norm
			h := 2 * cut
			if t != 0 {
				h = detmath.Sin(2*math.Pi*cut*t) / (math.Pi * t)
			}
			row[j] = float64(h * w)
			sum += row[j]
		}
		for j := range row {
			row[j] /= sum
		}
		taps[phase] = row
	}
	y := make([]float32, n)
	for i := range y {
		whole := int64(i) * int64(den)
		base, phase := int(whole/int64(num)), int(whole%int64(num))
		row := taps[phase]
		var acc float64
		for j, c := range row {
			k := base - half + 1 + j
			if k >= 0 && k < len(x) {
				acc += float64(float64(x[k]) * c)
			}
		}
		y[i] = float32(acc)
	}
	return y
}

func gcdOpus(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func besselOpus(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1; k <= 40; k++ {
		term *= (x * x / 4) / float64(k*k)
		sum += term
	}
	return sum
}

func floatWAV24Opus(x []float32, rate int) []byte {
	data := len(x) * 3
	pad := data % 2
	b := make([]byte, 0, 44+data+pad)
	b = append(b, "RIFF"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(36+data+pad))
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = binary.LittleEndian.AppendUint32(b, uint32(rate))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate*3))
	b = binary.LittleEndian.AppendUint16(b, 3)
	b = binary.LittleEndian.AppendUint16(b, 24)
	b = append(b, "data"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(data))
	for _, v := range x {
		q := int32(math.Round(math.Max(-1, math.Min(1, float64(v))) * 8388607))
		b = append(b, byte(q), byte(q>>8), byte(q>>16))
	}
	if pad == 1 {
		b = append(b, 0)
	}
	return b
}

func encodeOpusBankAsset(ffmpeg string, x []float32, rate, kbps int, file string) ([]byte, float64, error) {
	tmp, err := os.CreateTemp(os.Getenv("TMPDIR"), "bank*.wav")
	if err != nil {
		return nil, 0, err
	}
	defer os.Remove(tmp.Name())
	_, _ = tmp.Write(floatWAV32Opus(x, rate))
	_ = tmp.Close()
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-i", tmp.Name(), "-c:a", "libopus", "-b:a", fmt.Sprintf("%dk", kbps), "-vbr", "on", "-application", "audio", "-map_metadata", "-1", "-fflags", "+bitexact", "-flags:a", "+bitexact", file)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, 0, fmt.Errorf("ffmpeg: %v: %s", err, strings.TrimSpace(string(out)))
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, 0, err
	}
	dec, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-i", file, "-f", "f32le", "-ar", fmt.Sprint(rate), "-ac", "1", "-").Output()
	if err != nil {
		return nil, 0, err
	}
	if len(dec) != 4*len(x) {
		return nil, 0, fmt.Errorf("decodes to %d frames, want %d", len(dec)/4, len(x))
	}
	var sig, noise float64
	for i, v := range x {
		d := float64(math.Float32frombits(binary.LittleEndian.Uint32(dec[4*i:])))
		sig += float64(v) * float64(v)
		noise += (d - float64(v)) * (d - float64(v))
	}
	return data, 10 * math.Log10(sig/math.Max(noise, 1e-30)), nil
}

func floatWAV32Opus(x []float32, rate int) []byte {
	data := len(x) * 4
	b := make([]byte, 0, 44+data)
	b = append(b, "RIFF"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(36+data))
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 3)
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = binary.LittleEndian.AppendUint32(b, uint32(rate))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate*4))
	b = binary.LittleEndian.AppendUint16(b, 4)
	b = binary.LittleEndian.AppendUint16(b, 32)
	b = append(b, "data"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(data))
	for _, v := range x {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return b
}
