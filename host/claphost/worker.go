package claphost

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/audioasset"
)

const SampleRate = 48000

// PluginDescriptor describes a plugin exposed by a shared library.
type PluginDescriptor struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Vendor     string          `json:"vendor"`
	Version    string          `json:"version"`
	Features   []string        `json:"features"`
	Parameters []ParameterInfo `json:"parameters,omitempty"`
}

// ParameterInfo describes a parameter in the worker's common control interface.
type ParameterInfo struct {
	ID          uint32   `json:"id"`
	Name        string   `json:"name"`
	Module      string   `json:"module,omitempty"`
	Min         float64  `json:"min"`
	Max         float64  `json:"max"`
	Default     float64  `json:"default"`
	Value       float64  `json:"value"`
	Display     string   `json:"display,omitempty"`
	Flags       []string `json:"flags,omitempty"`
	FlagsRaw    uint32   `json:"flags_raw"`
	Stepped     bool     `json:"is_stepped,omitempty"`
	Hidden      bool     `json:"is_hidden,omitempty"`
	ReadOnly    bool     `json:"is_readonly,omitempty"`
	Bypass      bool     `json:"is_bypass,omitempty"`
	Automatable bool     `json:"is_automatable,omitempty"`
	Enum        bool     `json:"is_enum,omitempty"`
}

// InspectResult holds plugin descriptors and parameter metadata.
type InspectResult struct {
	Format       string             `json:"format"`
	Plugin       string             `json:"plugin"`
	PluginSHA256 string             `json:"plugin_sha256"`
	PluginID     string             `json:"plugin_id,omitempty"`
	Plugins      []PluginDescriptor `json:"plugins"`
	Parameters   []ParameterInfo    `json:"parameters,omitempty"`
}

// ParamOverride specifies a parameter value override passed to the plugin worker.
type ParamOverride struct {
	ID    string  `json:"id"`
	Value float64 `json:"value"`
}

// ParseParamOverride parses an "id=value" parameter override flag.
func ParseParamOverride(spec string) (ParamOverride, error) {
	id, rawVal, ok := strings.Cut(spec, "=")
	id = strings.TrimSpace(id)
	rawVal = strings.TrimSpace(rawVal)
	if !ok || id == "" || rawVal == "" {
		return ParamOverride{}, fmt.Errorf("invalid parameter override %q; expected id=value", spec)
	}
	val, err := strconv.ParseFloat(rawVal, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return ParamOverride{}, fmt.Errorf("invalid parameter value %q for %s", rawVal, id)
	}
	return ParamOverride{ID: id, Value: val}, nil
}

// FindWorker locates the isolated cicada-clap-worker executable.
func FindWorker(explicit string) (string, error) {
	workerName := "cicada-clap-worker"
	if runtime.GOOS == "windows" {
		workerName += ".exe"
	}
	var candidates []string
	if explicit != "" {
		candidates = append(candidates, explicit)
	}
	if env := strings.TrimSpace(os.Getenv("CICADA_CLAP_WORKER")); env != "" {
		candidates = append(candidates, env)
	}
	if self, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(self), workerName))
	}
	if found, err := exec.LookPath(workerName); err == nil {
		candidates = append(candidates, found)
	}
	candidates = append(candidates, filepath.Join("build", workerName))

	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		abs, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if info, err := os.Stat(abs); err == nil && info.Mode().IsRegular() {
			return abs, nil
		}
	}
	return "", fmt.Errorf("cicada-clap-worker not found; build it with `make build-plugin-worker` or set CICADA_CLAP_WORKER")
}

// FileSHA256 computes the SHA-256 digest of a regular file.
func FileSHA256(path string) (string, error) {
	digest, _, err := fileDigestAndSize(path)
	return digest, err
}

func fileDigestAndSize(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%s needs a regular file", path)
	}
	digest, err := audioasset.SHA256(f)
	if err != nil {
		return "", 0, err
	}
	return digest, info.Size(), nil
}

// ListPlugins runs the worker with --list to list plugin descriptors in pluginPath.
func ListPlugins(ctx context.Context, workerPath, pluginPath string) ([]PluginDescriptor, string, error) {
	worker, absPlugin, pinBefore, err := prepareWorkerAndPlugin(workerPath, pluginPath)
	if err != nil {
		return nil, "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd, err := workerCommand(ctx, worker, absPlugin, "--list", absPlugin)
	if err != nil {
		return nil, "", err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, "", workerError("the plugin inspector stopped", err, stderr.String())
	}
	var resp struct {
		Plugins []PluginDescriptor `json:"plugins"`
	}
	if err := decodeLastJSONLine(out, &resp); err != nil || resp.Plugins == nil {
		return nil, "", fmt.Errorf("the worker did not report plugin IDs; rebuild cicada-clap-worker")
	}
	pinAfter, err := FileSHA256(absPlugin)
	if err != nil || pinAfter != pinBefore {
		return nil, "", fmt.Errorf("the plugin file changed during inspection")
	}
	return resp.Plugins, pinBefore, nil
}

// Inspect lists plugin descriptors and inspects CLAP_EXT_PARAMS descriptors via the worker.
func Inspect(workerPath, pluginPath, pluginID string) (*InspectResult, error) {
	worker, absPlugin, pinBefore, err := prepareWorkerAndPlugin(workerPath, pluginPath)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	plugins, listedPin, err := ListPlugins(ctx, worker, absPlugin)
	if err != nil {
		return nil, err
	}
	if listedPin != pinBefore {
		return nil, fmt.Errorf("the plugin file changed during inspection")
	}
	result := &InspectResult{
		Format:       pluginFormat(absPlugin),
		Plugin:       absPlugin,
		PluginSHA256: pinBefore,
		PluginID:     pluginID,
		Plugins:      plugins,
	}
	// A VST3 or Audio Unit bundle can expose many classes. Do not instantiate them
	// all to populate a picker. Fetch controls only after a class is selected.
	if (result.Format == "vst3" || result.Format == "au") && pluginID == "" && len(plugins) > 1 {
		return result, nil
	}
	if pluginID != "" {
		found := false
		for _, p := range plugins {
			if p.ID == pluginID {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("plugin ID %q not found in %s", pluginID, absPlugin)
		}
	}

	args := []string{"-params", absPlugin}
	if pluginID != "" {
		args = append(args, pluginID)
	}
	cmd, err := workerCommand(ctx, worker, absPlugin, args...)
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, workerError("the plugin parameter inspector stopped", err, stderr.String())
	}

	if pluginID != "" {
		var single struct {
			PluginID   string          `json:"plugin_id"`
			Parameters []ParameterInfo `json:"parameters"`
		}
		if err := decodeLastJSONLine(out, &single); err != nil {
			return nil, fmt.Errorf("the worker did not report plugin parameters: %w", err)
		}
		if single.Parameters == nil {
			single.Parameters = []ParameterInfo{}
		}
		result.Parameters = single.Parameters
		for i := range result.Plugins {
			if result.Plugins[i].ID == pluginID {
				result.Plugins[i].Parameters = single.Parameters
			}
		}
	} else {
		var all struct {
			Plugins []PluginDescriptor `json:"plugins"`
		}
		if err := decodeLastJSONLine(out, &all); err != nil || all.Plugins == nil {
			return nil, fmt.Errorf("the worker did not report plugin parameters")
		}
		paramByID := make(map[string][]ParameterInfo, len(all.Plugins))
		for _, p := range all.Plugins {
			if p.Parameters == nil {
				p.Parameters = []ParameterInfo{}
			}
			paramByID[p.ID] = p.Parameters
		}
		for i := range result.Plugins {
			if params, ok := paramByID[result.Plugins[i].ID]; ok {
				result.Plugins[i].Parameters = params
			}
		}
		if len(result.Plugins) == 1 {
			result.PluginID = result.Plugins[0].ID
			result.Parameters = result.Plugins[0].Parameters
		}
	}

	pinAfter, err := FileSHA256(absPlugin)
	if err != nil || pinAfter != pinBefore {
		return nil, fmt.Errorf("the plugin file changed during parameter inspection")
	}
	return result, nil
}

// ChoosePlugin picks the matching plugin ID when pluginID is omitted.
func ChoosePlugin(plugins []PluginDescriptor, wantFeature string) (string, error) {
	if len(plugins) == 1 {
		return plugins[0].ID, nil
	}
	var chosen []string
	for _, plugin := range plugins {
		for _, feature := range plugin.Features {
			if feature == wantFeature {
				chosen = append(chosen, plugin.ID)
				break
			}
		}
	}
	if len(chosen) == 1 {
		return chosen[0], nil
	}
	return "", fmt.Errorf("inspect this file with `cicada plugin inspect`, then choose a plugin with --id")
}

func prepareWorkerAndPlugin(workerPath, pluginPath string) (string, string, string, error) {
	if strings.TrimSpace(pluginPath) == "" {
		return "", "", "", fmt.Errorf("choose a plugin file or bundle")
	}
	worker, err := FindWorker(workerPath)
	if err != nil {
		return "", "", "", err
	}
	absPlugin, err := ResolvePluginPath(pluginPath)
	if err != nil {
		return "", "", "", err
	}
	pin, err := FileSHA256(absPlugin)
	if err != nil {
		return "", "", "", fmt.Errorf("read plugin: %w", err)
	}
	return worker, absPlugin, pin, nil
}

func decodeLastJSONLine(data []byte, dst any) error {
	lines := bytes.Split(bytes.TrimSpace(data), []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		if err := json.Unmarshal(line, dst); err == nil {
			return nil
		}
	}
	return fmt.Errorf("no valid JSON line in worker output")
}

func workerError(prefix string, err error, stderr string) error {
	msg := strings.TrimSpace(stderr)
	if msg != "" {
		return fmt.Errorf("%s: %w (%s)", prefix, err, msg)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

// WriteFloat32WAV wraps a raw interleaved stereo float32 PCM file into an IEEE float32 WAV.
func WriteFloat32WAV(path, rawPath string, rate int, frames int64) (err error) {
	data, err := os.Open(rawPath)
	if err != nil {
		return err
	}
	defer data.Close()
	info, err := data.Stat()
	if err != nil || info.Size() != frames*8 {
		return fmt.Errorf("the worker returned the wrong number of audio frames")
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	var header [44]byte
	copy(header[:], "RIFF")
	copy(header[8:], "WAVEfmt ")
	copy(header[36:], "data")
	binary.LittleEndian.PutUint32(header[4:], uint32(info.Size()+36))
	binary.LittleEndian.PutUint32(header[16:], 16)
	binary.LittleEndian.PutUint16(header[20:], 3)
	binary.LittleEndian.PutUint16(header[22:], 2)
	binary.LittleEndian.PutUint32(header[24:], uint32(rate))
	binary.LittleEndian.PutUint32(header[28:], uint32(rate)*8)
	binary.LittleEndian.PutUint16(header[32:], 8)
	binary.LittleEndian.PutUint16(header[34:], 32)
	binary.LittleEndian.PutUint32(header[40:], uint32(info.Size()))
	if _, err := out.Write(header[:]); err != nil {
		return err
	}
	_, err = io.Copy(out, data)
	return err
}

// ExtractFloat32RawFromWAV decodes a mono or stereo WAV into raw interleaved stereo float32 PCM.
func ExtractFloat32RawFromWAV(wavPath, rawOutPath string) (audioasset.WAVHeader, error) {
	in, err := os.Open(wavPath)
	if err != nil {
		return audioasset.WAVHeader{}, err
	}
	defer in.Close()
	hdr, err := audioasset.ReadWAVHeader(in)
	if err != nil {
		return audioasset.WAVHeader{}, err
	}
	if _, err := in.Seek(hdr.DataOffset, io.SeekStart); err != nil {
		return audioasset.WAVHeader{}, err
	}
	out, err := os.OpenFile(rawOutPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return audioasset.WAVHeader{}, err
	}
	defer out.Close()

	if hdr.Encoding == "float" && hdr.Channels == 2 && hdr.BitDepth == 32 {
		if _, err := io.CopyN(out, in, hdr.Frames*8); err != nil {
			return audioasset.WAVHeader{}, err
		}
		return hdr, nil
	}

	bytesPerSample := hdr.BitDepth / 8
	frameBytes := hdr.Channels * bytesPerSample
	buf := make([]byte, frameBytes*512)
	outBuf := make([]byte, 8*512)
	remaining := hdr.Frames
	for remaining > 0 {
		chunk := min(remaining, 512)
		n := int(chunk) * frameBytes
		if _, err := io.ReadFull(in, buf[:n]); err != nil {
			return audioasset.WAVHeader{}, err
		}
		for i := 0; i < int(chunk); i++ {
			off := i * frameBytes
			l := decodeSample(buf[off:off+bytesPerSample], hdr.Encoding, hdr.BitDepth)
			r := l
			if hdr.Channels == 2 {
				r = decodeSample(buf[off+bytesPerSample:off+2*bytesPerSample], hdr.Encoding, hdr.BitDepth)
			}
			binary.LittleEndian.PutUint32(outBuf[i*8:], math.Float32bits(l))
			binary.LittleEndian.PutUint32(outBuf[i*8+4:], math.Float32bits(r))
		}
		if _, err := out.Write(outBuf[:int(chunk)*8]); err != nil {
			return audioasset.WAVHeader{}, err
		}
		remaining -= chunk
	}
	return hdr, nil
}

func decodeSample(b []byte, encoding string, bits int) float32 {
	if encoding == "float" && bits == 32 {
		return math.Float32frombits(binary.LittleEndian.Uint32(b))
	}
	switch bits {
	case 16:
		v := int16(binary.LittleEndian.Uint16(b))
		return float32(v) / 32768.0
	case 24:
		u := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
		if u&0x800000 != 0 {
			u |= 0xff000000
		}
		return float32(int32(u)) / 8388608.0
	case 32:
		v := int32(binary.LittleEndian.Uint32(b))
		return float32(float64(v) / 2147483648.0)
	}
	return 0
}
