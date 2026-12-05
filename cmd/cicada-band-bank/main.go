// cicada-band-bank derives the sample bank a browser band plays from.
//
//	cicada-band-bank -packs <folder of instrument packs> -out <folder>
//
// For each pack in the folder it writes a band pack in <out>/packs/<name>: the
// same zones and settings, every recording resampled to the output rate (48 kHz
// by default, so the browser decodes it without a second conversion), and the
// config naming a short resampler filter (-taps). Scores that declare these
// packs compile to band images (cicada game-score, kernelimage.EncodeBand).
//
// It also writes the bank itself in <out>/bank: one Opus file per recording,
// named by the ID the compiled image uses for it, and bank.json, which lists
// each file with its hash, size, frame count and rate. A host fetches the files
// an image needs, decodes each once and gives the kernel its PCM before init.
//
// The Opus files are lossy and every decoder rounds a little differently, so the
// browser's output matches `cicada render` of the band pack closely and not
// bit for bit. The tool decodes each file with ffmpeg and reports the signal to
// error ratio and refuses a file whose decoded frame count differs.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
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

// BankFormat names bank.json.
const BankFormat = "cicada.sample-bank/1"

// Bank is bank.json.
type Bank struct {
	Format string      `json:"format"`
	Codec  string      `json:"codec"`
	Rate   int         `json:"rate"`
	Assets []BankAsset `json:"assets"`
}

// BankAsset is one recording: ID is the 16 hex digits of the image's asset ID.
type BankAsset struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Bytes    int64  `json:"bytes"`
	Frames   int    `json:"frames"`
	Channels int    `json:"channels"`
}

func main() {
	packs := flag.String("packs", "", "folder of source instrument packs, one per subfolder")
	out := flag.String("out", "", "output folder (packs/ and bank/ are written inside)")
	rate := flag.Int("rate", 48000, "output rate of the band packs and the bank")
	taps := flag.Int("taps", 32, "resampler filter of the band packs: 0 (full), 48 or 32")
	kbps := flag.Int("kbps", 64, "Opus bit rate in kb/s")
	loopSeconds := flag.Float64("loop-seconds", 1, "cut each sustain loop to this many seconds (0 keeps the recorded loop)")
	loudLayer := flag.Bool("loud-layer", true, "keep only the loudest recorded layer of a sustained (looped) instrument")
	ffmpeg := flag.String("ffmpeg", "ffmpeg", "ffmpeg with libopus")
	flag.Parse()
	if *packs == "" || *out == "" || !sample.ValidFilterTaps(*taps) {
		fmt.Fprintln(os.Stderr, "usage: cicada-band-bank -packs <folder> -out <folder> [-rate 48000] [-taps 32] [-kbps 64]")
		os.Exit(2)
	}
	if err := run(*packs, *out, *rate, *taps, *kbps, *ffmpeg, bankOptions{loopSeconds: *loopSeconds, loudLayer: *loudLayer}); err != nil {
		fmt.Fprintln(os.Stderr, "cicada-band-bank:", err)
		os.Exit(1)
	}
}

// bankOptions are the choices that make a band bank smaller than the packs it
// derives from; both change the sound a little, and docs/sampler/band.md says how.
type bankOptions struct {
	loopSeconds float64
	loudLayer   bool
}

func run(packsDir, out string, rate, taps, kbps int, ffmpeg string, opts bankOptions) error {
	entries, err := os.ReadDir(packsDir)
	if err != nil {
		return err
	}
	bankDir := filepath.Join(out, "bank")
	if err := os.MkdirAll(filepath.Join(bankDir, "samples"), 0o755); err != nil {
		return err
	}
	bank := Bank{Format: BankFormat, Codec: "opus", Rate: rate}
	seen := map[string]bool{}
	var totalFrames, totalBytes int
	var worst float64 = math.Inf(1)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if _, err := os.Stat(filepath.Join(packsDir, name, "manifest.json")); err != nil {
			continue
		}
		dest := filepath.Join(out, "packs", name)
		if err := derivePack(filepath.Join(packsDir, name), dest, rate, taps, opts); err != nil {
			return fmt.Errorf("pack %s: %w", name, err)
		}
		ids, err := imageIDs(dest, rate)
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
			data, snr, err := encodeOpus(ffmpeg, a.pcm, rate, kbps, file)
			if err != nil {
				return fmt.Errorf("pack %s asset %s: %w", name, hexID, err)
			}
			worst = math.Min(worst, snr)
			sum := sha256.Sum256(data)
			bank.Assets = append(bank.Assets, BankAsset{ID: hexID, Path: "samples/" + hexID + ".opus", SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data)), Frames: len(a.pcm), Channels: 1})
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

type derived struct {
	id  uint64
	pcm []float32
}

// imageIDs loads the written band pack the way a compile does and returns the
// ID and PCM of each asset a zone plays.
func imageIDs(dir string, rate int) ([]derived, error) {
	pack, err := instrumentpack.Open(dir, "manifest.json", "")
	if err != nil {
		return nil, err
	}
	prepared, err := pack.Decode(rate)
	if err != nil {
		return nil, err
	}
	var out []derived
	have := map[uint64]bool{}
	for _, z := range prepared.Zones {
		id := kernelimage.AssetID(z.Region.Left, z.Region.Right)
		if !have[id] {
			have[id] = true
			out = append(out, derived{id: id, pcm: z.Region.Left})
		}
	}
	return out, nil
}

func derivePack(src, dest string, rate, taps int, opts bankOptions) error {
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
	m.Zones = shapeZones(m.Zones, pcm, m.Assets, opts)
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
	scale := map[string][2]int{} // asset -> source rate, new rate
	frames := map[string]int{}
	for _, a := range m.Assets {
		x, ok := pcm[a.ID]
		if !ok || !played[a.ID] {
			continue // an asset no zone plays
		}
		y := resample(x, a.Rate, rate)
		wav := floatWAV24(y, rate)
		var gz bytes.Buffer
		w, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
		w.Write(wav)
		w.Close()
		pcmSum := sha256.Sum256(float32Bytes(y))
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
			// A bound that does not scale to a whole frame rounds to the nearest.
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

// shapeZones applies the options to a pack's zones (at the source rate, where
// the loop bounds are whole frames) and cuts the recordings they no longer
// play. It rewrites pcm in place to the frames each asset keeps.
func shapeZones(zones []instrumentpack.Zone, pcm map[string][]float32, assets []instrumentpack.Asset, opts bankOptions) []instrumentpack.Zone {
	rates := map[string]int{}
	for _, a := range assets {
		rates[a.ID] = a.Rate
	}
	looped := false
	for _, z := range zones {
		looped = looped || z.Loop
	}
	if looped && opts.loudLayer {
		// Per pitch group, the loudest layer plays at every velocity.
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
		cut := map[string]int{} // asset -> frames to keep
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

func float32Bytes(x []float32) []byte {
	b := make([]byte, 0, 4*len(x))
	for _, v := range x {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return b
}

// resample converts x from rate in to rate out with a Kaiser-windowed sinc,
// 128 taps at the lower rate. Products round to float64 before they add, so
// the result is the same bit for bit on every architecture.
func resample(x []float32, in, out int) []float32 {
	if in == out {
		return append([]float32(nil), x...)
	}
	g := gcd(in, out)
	num, den := out/g, in/g // out = in * num / den
	n := int(int64(len(x)) * int64(num) / int64(den))
	const half = 64
	const beta = 10.0
	cut := .5 * math.Min(1, float64(out)/float64(in)) * .96
	norm := bessel(beta)
	// The source position of output i is i*den/num: only num fractional phases
	// occur, so each phase's taps are computed once.
	taps := make([][]float64, num)
	for phase := range taps {
		frac := float64(phase) / float64(num)
		row := make([]float64, 2*half)
		var sum float64
		for j := range row {
			t := frac - float64(j-half+1) // pos - k for k = base-half+1+j
			u := t / half
			if u*u >= 1 {
				continue
			}
			w := bessel(beta*math.Sqrt(1-float64(u*u))) / norm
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

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func bessel(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1; k <= 40; k++ {
		term *= (x * x / 4) / float64(k*k)
		sum += term
	}
	return sum
}

// floatWAV24 writes mono 24-bit PCM, clamping to full scale.
func floatWAV24(x []float32, rate int) []byte {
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

// encodeOpus writes x as an Ogg Opus file, decodes it again and returns the
// file, and the signal to error ratio of the round trip in dB. It refuses a
// file whose decoded length differs from x.
func encodeOpus(ffmpeg string, x []float32, rate, kbps int, file string) ([]byte, float64, error) {
	tmp, err := os.CreateTemp(os.Getenv("TMPDIR"), "bank*.wav")
	if err != nil {
		return nil, 0, err
	}
	defer os.Remove(tmp.Name())
	tmp.Write(floatWAV32(x, rate))
	tmp.Close()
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

func floatWAV32(x []float32, rate int) []byte {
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
