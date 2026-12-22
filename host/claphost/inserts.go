package claphost

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// MaxInserts bounds the number of additional worker processes per track.
const MaxInserts = 8

// Insert describes an effect after the track's instrument or first effect.
type Insert struct {
	Automation   []AutomationLane
	PluginPath   string
	PluginID     string
	PluginSHA256 string
	Params       []ParamOverride
	StatePath    string
}

// FrozenInsert records the processing order and settings in a frozen take.
type FrozenInsert struct {
	Automation    []AutomationLane `json:"automation,omitempty"`
	Format        string           `json:"format"`
	Plugin        string           `json:"plugin"`
	PluginID      string           `json:"plugin_id"`
	PluginSHA256  string           `json:"plugin_sha256"`
	Params        []ParamOverride  `json:"params,omitempty"`
	LatencyFrames uint32           `json:"latency_frames"`
	State         string           `json:"state,omitempty"`
	StateSHA256   string           `json:"state_sha256,omitempty"`
}

func insertStatePath(wav string, index int, format string) string {
	return fmt.Sprintf("%s.insert-%02d.%s-state", wav, index+1, format)
}

// Each worker compensates its own latency. Only the first render extends
// the timeline with silence for decay. Every insert sees the same duration.
func renderEffect(ctx context.Context, worker, timeline string, fx Insert, in, out, state string, tailFrames int64) (uint32, error) {
	args := []string{"-effect", "-plugin", fx.PluginPath, "-id", fx.PluginID,
		"-in", in, "-out", out, "-rate", strconv.Itoa(SampleRate),
		"-tail-frames", strconv.FormatInt(tailFrames, 10), "-state-out", state}
	if fx.StatePath != "" {
		args = append(args, "-state", fx.StatePath)
	}
	for _, param := range fx.Params {
		args = append(args, "-param", param.ID+"="+strconv.FormatFloat(param.Value, 'g', -1, 64))
	}
	args, err := automationArgs(args, out+".automation", fx.Automation)
	if err != nil {
		return 0, err
	}
	args = append(args, "-transport", timeline)
	cmd, err := workerCommand(ctx, worker, fx.PluginPath, args...)
	if err != nil {
		return 0, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	report, err := cmd.Output()
	if err != nil {
		return 0, workerError("the offline plugin worker stopped", err, stderr.String())
	}
	var result struct {
		Latency uint32 `json:"latency_frames"`
	}
	if err := decodeLastJSONLine(report, &result); err != nil {
		return 0, fmt.Errorf("the offline plugin worker did not report a result")
	}
	return result.Latency, nil
}

func renderInsert(ctx context.Context, worker, timeline string, fx Insert, input, output, state string) (FrozenInsert, error) {
	_, path, pin, err := prepareWorkerAndPlugin(worker, fx.PluginPath)
	if err != nil {
		return FrozenInsert{}, err
	}
	if fx.PluginSHA256 != "" && pin != fx.PluginSHA256 {
		return FrozenInsert{}, fmt.Errorf("the live effect binary changed before freeze")
	}
	fx.PluginPath = path
	if fx.PluginID == "" {
		descs, _, err := ListPlugins(ctx, worker, path)
		if err != nil {
			return FrozenInsert{}, err
		}
		fx.PluginID, err = ChoosePlugin(descs, "audio-effect")
		if err != nil {
			return FrozenInsert{}, err
		}
	}
	fx.Automation, err = prepareAutomation(worker, path, fx.PluginID, fx.Automation)
	if err != nil {
		return FrozenInsert{}, err
	}
	latency, err := renderEffect(ctx, worker, timeline, fx, input, output, state, 0)
	if err != nil {
		return FrozenInsert{}, err
	}
	if after, err := FileSHA256(path); err != nil || after != pin {
		return FrozenInsert{}, fmt.Errorf("the effect binary changed during freeze")
	}
	return FrozenInsert{Format: pluginFormat(path), Plugin: path, PluginID: fx.PluginID, PluginSHA256: pin,
		LatencyFrames: latency, Params: fx.Params, Automation: fx.Automation}, nil
}

func (r *FreezeResult) renderInserts(ctx context.Context, worker, timeline, dir, raw string, effects []Insert) (string, error) {
	for i, fx := range effects {
		next := filepath.Join(dir, fmt.Sprintf("insert-%d.f32", i))
		state := filepath.Join(dir, fmt.Sprintf("insert-%d.state", i))
		processed, err := renderInsert(ctx, worker, timeline, fx, raw, next, state)
		if err != nil {
			return "", fmt.Errorf("insert %d (%s): %w", i+1, fx.PluginPath, err)
		}
		if _, err := os.Stat(state); err == nil {
			processed.State = insertStatePath(r.WAV, i, processed.Format)
			processed.StateSHA256, err = FileSHA256(state)
			if err != nil {
				return "", err
			}
			if err := publishFile(state, processed.State); err != nil {
				return "", err
			}
			if err := r.published(processed.State); err != nil {
				return "", err
			}
		} else if !os.IsNotExist(err) {
			return "", err
		}
		r.Inserts = append(r.Inserts, processed)
		r.LatencyFrames += processed.LatencyFrames
		if err := os.Remove(raw); err != nil {
			return "", err
		}
		raw = next
	}
	return raw, nil
}
