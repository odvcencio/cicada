package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"m31labs.dev/cicada/host/claphost"
)

const (
	pluginSchema = "cicada.plugin.v1"
	pluginUsage  = "usage: cicada plugin <list|inspect|presets|freeze|unfreeze> [flags]"
)

type pluginDocument struct {
	Automation    []claphost.AutomationLane   `json:"automation,omitempty"`
	Presets       []string                    `json:"presets,omitempty"`
	Inserts       []claphost.FrozenInsert     `json:"inserts,omitempty"`
	Format        string                      `json:"format,omitempty"`
	Schema        string                      `json:"schema"`
	Command       string                      `json:"command,omitempty"`
	Plugins       []claphost.DiscoveredPlugin `json:"plugins,omitempty"`
	Inspect       *claphost.InspectResult     `json:"inspect,omitempty"`
	Plugin        string                      `json:"plugin,omitempty"`
	PluginID      string                      `json:"plugin_id,omitempty"`
	PluginSHA256  string                      `json:"plugin_sha256,omitempty"`
	Parameters    []claphost.ParameterInfo    `json:"parameters,omitempty"`
	Descriptors   []claphost.PluginDescriptor `json:"descriptors,omitempty"`
	Mode          string                      `json:"mode,omitempty"`
	SourceTrack   string                      `json:"source_track,omitempty"`
	FrozenTrack   string                      `json:"frozen_track,omitempty"`
	AssetID       string                      `json:"asset_id,omitempty"`
	ClipID        string                      `json:"clip_id,omitempty"`
	PlaceID       string                      `json:"place_id,omitempty"`
	WAV           string                      `json:"wav,omitempty"`
	WAVSHA256     string                      `json:"wav_sha256,omitempty"`
	Frames        int64                       `json:"frames,omitempty"`
	Rate          int                         `json:"rate,omitempty"`
	LatencyFrames uint32                      `json:"latency_frames,omitempty"`
	NoteDialect   string                      `json:"note_dialect,omitempty"`
	State         string                      `json:"state,omitempty"`
	StateSHA256   string                      `json:"state_sha256,omitempty"`
	MetadataFile  string                      `json:"metadata_file,omitempty"`
	Params        []claphost.ParamOverride    `json:"params,omitempty"`
	Score         string                      `json:"score,omitempty"`
	ScoreWritten  *bool                       `json:"score_written,omitempty"`
	Diff          string                      `json:"diff,omitempty"`
	Error         *jsonError                  `json:"error,omitempty"`
}

func pluginCommand(args []string, stdout, stderr io.Writer) int {
	asJSON := hasJSONFlag(args)
	fail := func(code int, errCode, msg string) int {
		if asJSON {
			_ = writeAgentJSON(stdout, pluginDocument{
				Schema: pluginSchema,
				Error:  &jsonError{Code: errCode, Message: msg},
			})
		}
		fmt.Fprintln(stderr, msg)
		return code
	}

	if len(args) == 0 {
		return fail(2, "usage", pluginUsage)
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "presets":
		for _, arg := range rest {
			if arg != "--json" && arg != "--json=true" {
				return fail(2, "usage", "usage: cicada plugin presets [--json]")
			}
		}
		names, err := presetNames()
		if err != nil {
			return fail(1, "preset_list_failed", err.Error())
		}
		if asJSON {
			if err := writeAgentJSON(stdout, pluginDocument{Schema: pluginSchema, Command: "presets", Presets: names}); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
		} else {
			for _, name := range names {
				fmt.Fprintln(stdout, name)
			}
		}
		return 0
	case "list":
		return runPluginList(rest, asJSON, stdout, stderr)
	case "inspect":
		return runPluginInspect(rest, asJSON, stdout, stderr)
	case "freeze":
		return runPluginFreeze(rest, asJSON, stdout, stderr)
	case "unfreeze":
		return runPluginUnfreeze(rest, asJSON, stdout, stderr)
	default:
		return fail(2, "usage", fmt.Sprintf("unknown plugin subcommand %q\n%s", sub, pluginUsage))
	}
}

func runPluginList(args []string, asJSON bool, stdout, stderr io.Writer) int {
	var dirs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json" || arg == "--json=true":
		case arg == "--dir":
			if i+1 >= len(args) {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--dir requires a directory path")
			}
			i++
			dirs = append(dirs, args[i])
		case strings.HasPrefix(arg, "--dir="):
			dirs = append(dirs, strings.TrimPrefix(arg, "--dir="))
		default:
			return writePluginError(asJSON, stdout, stderr, 2, "usage", "usage: cicada plugin list [--dir <path>] [--json]")
		}
	}

	var plugins []claphost.DiscoveredPlugin
	var err error
	if len(dirs) > 0 {
		for _, dir := range dirs {
			info, statErr := os.Stat(dir)
			if statErr != nil || !info.IsDir() {
				return writePluginError(asJSON, stdout, stderr, 1, "invalid_directory", fmt.Sprintf("plugin directory does not exist: %s", dir))
			}
		}
		plugins, err = claphost.DiscoverInDirs(dirs...)
	} else {
		plugins, err = claphost.Discover()
	}
	if err != nil {
		return writePluginError(asJSON, stdout, stderr, 1, "discover_failed", err.Error())
	}
	if plugins == nil {
		plugins = []claphost.DiscoveredPlugin{}
	}
	if asJSON {
		for i := range plugins {
			plugins[i].Path = jsonPath(plugins[i].Path)
			if plugins[i].Bundle != "" {
				plugins[i].Bundle = jsonPath(plugins[i].Bundle)
			}
		}
		if err := writeAgentJSON(stdout, pluginDocument{
			Schema:  pluginSchema,
			Command: "list",
			Plugins: plugins,
		}); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if len(plugins) == 0 {
		fmt.Fprintln(stdout, "no compatible plugins found")
		return 0
	}
	for _, p := range plugins {
		short := p.SHA256
		if len(short) > 12 {
			short = short[:12]
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\n", p.Name, p.Format, short, p.Path)
	}
	return 0
}

func runPluginInspect(args []string, asJSON bool, stdout, stderr io.Writer) int {
	var pluginPath, pluginID string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json" || arg == "--json=true":
		case arg == "--id":
			if i+1 >= len(args) {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--id requires a plugin ID")
			}
			i++
			pluginID = args[i]
		case strings.HasPrefix(arg, "--id="):
			pluginID = strings.TrimPrefix(arg, "--id=")
		case strings.HasPrefix(arg, "-"):
			return writePluginError(asJSON, stdout, stderr, 2, "usage", fmt.Sprintf("unknown flag %q", arg))
		default:
			if pluginPath != "" {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "usage: cicada plugin inspect <plugin> [--id <id>] [--json]")
			}
			pluginPath = arg
		}
	}
	if pluginPath == "" {
		return writePluginError(asJSON, stdout, stderr, 2, "usage", "usage: cicada plugin inspect <plugin> [--id <id>] [--json]")
	}
	res, err := claphost.Inspect("", pluginPath, pluginID)
	if err != nil {
		return writePluginError(asJSON, stdout, stderr, 1, "inspect_failed", err.Error())
	}
	if asJSON {
		doc := pluginDocument{
			Schema:       pluginSchema,
			Command:      "inspect",
			Format:       res.Format,
			Plugin:       jsonPath(res.Plugin),
			PluginID:     res.PluginID,
			PluginSHA256: res.PluginSHA256,
			Descriptors:  res.Plugins,
			Parameters:   res.Parameters,
		}
		if err := writeAgentJSON(stdout, doc); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "plugin: %s (sha256:%s)\n", res.Plugin, res.PluginSHA256)
	if (res.Format == "vst3" || res.Format == "au") && len(res.Plugins) > 1 && res.PluginID == "" {
		fmt.Fprintln(stdout, "Pass --id to inspect controls for one of these plugins.")
	}
	for _, p := range res.Plugins {
		fmt.Fprintf(stdout, "  %s  %s (%s %s) [%s]\n", p.ID, p.Name, p.Vendor, p.Version, strings.Join(p.Features, ", "))
		for _, param := range p.Parameters {
			mod := ""
			if param.Module != "" {
				mod = param.Module + "/"
			}
			fmt.Fprintf(stdout, "    param %d: %s%s = %g (%s) [%g..%g, default %g] flags=%s\n",
				param.ID, mod, param.Name, param.Value, param.Display, param.Min, param.Max, param.Default, strings.Join(param.Flags, ","))
		}
	}
	return 0
}

func runPluginFreeze(args []string, asJSON bool, stdout, stderr io.Writer) int {
	var scorePath, track, pluginPath, pluginID, statePath, outDir string
	var effect, write bool
	var preset string
	var inserts []claphost.Insert
	var overrides []claphost.ParamOverride
	var lanes []claphost.AutomationLane
	tail := 2 * time.Second

	for i := 0; i < len(args); i++ {
		arg := args[i]
		takeValue := func(flagName string) (string, bool) {
			if val, ok := strings.CutPrefix(arg, flagName+"="); ok {
				return val, true
			}
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}
		switch {
		case arg == "--json" || arg == "--json=true":
		case arg == "--effect" || arg == "--effect=true":
			effect = true
		case arg == "--write" || arg == "--write=true":
			write = true
		case arg == "--track" || strings.HasPrefix(arg, "--track="):
			v, ok := takeValue("--track")
			if !ok {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--track requires a track name")
			}
			track = v
		case arg == "--plugin" || strings.HasPrefix(arg, "--plugin="):
			v, ok := takeValue("--plugin")
			if !ok {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--plugin requires a plugin file or bundle")
			}
			pluginPath = v
		case arg == "--preset" || strings.HasPrefix(arg, "--preset="):
			v, ok := takeValue("--preset")
			if !ok || v == "" || preset != "" {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--preset requires one saved preset name")
			}
			preset = v
		case arg == "--insert" || strings.HasPrefix(arg, "--insert="):
			v, ok := takeValue("--insert")
			if !ok || v == "" || len(inserts) >= claphost.MaxInserts {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", fmt.Sprintf("--insert requires an effect path, up to %d inserts", claphost.MaxInserts))
			}
			inserts = append(inserts, claphost.Insert{PluginPath: v})
		case arg == "--id" || strings.HasPrefix(arg, "--id="):
			v, ok := takeValue("--id")
			if !ok {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--id requires a plugin ID")
			}
			if len(inserts) > 0 {
				inserts[len(inserts)-1].PluginID = v
			} else {
				pluginID = v
			}
		case arg == "--automate" || strings.HasPrefix(arg, "--automate="):
			v, ok := takeValue("--automate")
			if !ok {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--automate requires parameter=beat:value,beat:value")
			}
			lane, err := claphost.ParseAutomation(v)
			if err != nil {
				return writePluginError(asJSON, stdout, stderr, 2, "invalid_automation", err.Error())
			}
			if len(inserts) > 0 {
				fx := &inserts[len(inserts)-1]
				fx.Automation = append(fx.Automation, lane)
			} else {
				lanes = append(lanes, lane)
			}
		case arg == "--param" || strings.HasPrefix(arg, "--param="):
			v, ok := takeValue("--param")
			if !ok {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--param requires id=value")
			}
			ov, err := claphost.ParseParamOverride(v)
			if err != nil {
				return writePluginError(asJSON, stdout, stderr, 2, "invalid_param", err.Error())
			}
			if len(inserts) > 0 {
				fx := &inserts[len(inserts)-1]
				fx.Params = append(fx.Params, ov)
			} else {
				overrides = append(overrides, ov)
			}
		case arg == "--state" || strings.HasPrefix(arg, "--state="):
			v, ok := takeValue("--state")
			if !ok {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--state requires a file path")
			}
			if len(inserts) > 0 {
				inserts[len(inserts)-1].StatePath = v
			} else {
				statePath = v
			}
		case arg == "--tail" || strings.HasPrefix(arg, "--tail="):
			v, ok := takeValue("--tail")
			if !ok {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--tail requires a duration")
			}
			d, err := time.ParseDuration(v)
			if err != nil {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", fmt.Sprintf("invalid --tail %q: %v", v, err))
			}
			tail = d
		case arg == "--out" || strings.HasPrefix(arg, "--out="):
			v, ok := takeValue("--out")
			if !ok {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--out requires a directory path")
			}
			outDir = v
		case strings.HasPrefix(arg, "-"):
			return writePluginError(asJSON, stdout, stderr, 2, "usage", fmt.Sprintf("unknown flag %q", arg))
		default:
			if scorePath != "" {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "usage: cicada plugin freeze <score.cicada> --track <track> --plugin <plugin> [flags]")
			}
			scorePath = arg
		}
	}

	if scorePath == "" || track == "" || (pluginPath == "" && preset == "") {
		return writePluginError(asJSON, stdout, stderr, 2, "usage", "usage: cicada plugin freeze <score.cicada> --track <track> --plugin <plugin> [--id <id>] [--effect] [--param id=val] [--state <file>] [--tail 2s] [--out <dir>] [--write] [--json]")
	}

	opts := claphost.FreezeOptions{
		Automation: lanes,
		Inserts:    inserts,
		ScorePath:  scorePath,
		Track:      track,
		PluginPath: pluginPath,
		PluginID:   pluginID,
		Params:     overrides,
		StatePath:  statePath,
		Tail:       tail,
		OutDir:     outDir,
		Write:      write,
	}
	if preset != "" {
		if pluginPath != "" || effect || pluginID != "" || len(overrides) > 0 || len(lanes) > 0 || statePath != "" || len(inserts) > 0 {
			return writePluginError(asJSON, stdout, stderr, 2, "usage", "--preset supplies the whole chain and cannot be combined with plugin settings")
		}
		saved, err := readPluginPreset(preset)
		if err != nil {
			return writePluginError(asJSON, stdout, stderr, 1, "preset_failed", err.Error())
		}
		saved.applyToFreeze(&opts)
		effect = saved.Mode == "effect"
	}
	var res *claphost.FreezeResult
	var err error
	if effect {
		res, err = claphost.FreezeEffect(context.Background(), opts)
	} else {
		res, err = claphost.FreezeInstrument(context.Background(), opts)
	}
	if err != nil {
		return writePluginError(asJSON, stdout, stderr, 1, "freeze_failed", err.Error())
	}

	if asJSON {
		written := res.ScoreWritten
		doc := pluginDocument{
			Schema:        pluginSchema,
			Command:       "freeze",
			Automation:    res.Automation,
			Inserts:       res.Inserts,
			Mode:          res.Mode,
			Format:        res.Format,
			Plugin:        jsonPath(res.Plugin),
			PluginID:      res.PluginID,
			PluginSHA256:  res.PluginSHA256,
			SourceTrack:   res.SourceTrack,
			FrozenTrack:   res.FrozenTrack,
			AssetID:       res.AssetID,
			ClipID:        res.ClipID,
			PlaceID:       res.PlaceID,
			WAV:           jsonPath(res.WAV),
			WAVSHA256:     res.WAVSHA256,
			Frames:        res.Frames,
			Rate:          res.Rate,
			LatencyFrames: res.LatencyFrames,
			NoteDialect:   res.NoteDialect,
			State:         jsonPath(res.State),
			StateSHA256:   res.StateSHA256,
			MetadataFile:  jsonPath(res.MetadataFile),
			Params:        res.Params,
			Score:         jsonPath(res.Score),
			ScoreWritten:  &written,
			Diff:          res.Diff,
		}
		if err := writeAgentJSON(stdout, doc); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(stdout, "frozen %s (%s) -> %s (%d frames, %d Hz, latency %d frames, written=%t)\n",
		res.SourceTrack, res.Mode, filepath.ToSlash(res.WAV), res.Frames, res.Rate, res.LatencyFrames, res.ScoreWritten)
	if !res.ScoreWritten && res.Diff != "" {
		fmt.Fprint(stdout, res.Diff)
	}
	return 0
}

func runPluginUnfreeze(args []string, asJSON bool, stdout, stderr io.Writer) int {
	var scorePath, track string
	var write bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json" || arg == "--json=true":
		case arg == "--write" || arg == "--write=true":
			write = true
		case arg == "--track":
			if i+1 >= len(args) {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "--track requires a track name")
			}
			i++
			track = args[i]
		case strings.HasPrefix(arg, "--track="):
			track = strings.TrimPrefix(arg, "--track=")
		case strings.HasPrefix(arg, "-"):
			return writePluginError(asJSON, stdout, stderr, 2, "usage", fmt.Sprintf("unknown flag %q", arg))
		default:
			if scorePath != "" {
				return writePluginError(asJSON, stdout, stderr, 2, "usage", "usage: cicada plugin unfreeze <score.cicada> --track <track> [--write] [--json]")
			}
			scorePath = arg
		}
	}
	if scorePath == "" || track == "" {
		return writePluginError(asJSON, stdout, stderr, 2, "usage", "usage: cicada plugin unfreeze <score.cicada> --track <track> [--write] [--json]")
	}

	res, err := claphost.Unfreeze(claphost.UnfreezeOptions{
		ScorePath: scorePath,
		Track:     track,
		Write:     write,
	})
	if err != nil {
		code := "unfreeze_failed"
		if errors.Is(err, os.ErrNotExist) {
			code = "unreadable_score"
		}
		return writePluginError(asJSON, stdout, stderr, 1, code, err.Error())
	}
	if asJSON {
		written := res.ScoreWritten
		doc := pluginDocument{
			Schema:       pluginSchema,
			Command:      "unfreeze",
			Format:       res.Format,
			Score:        jsonPath(res.Score),
			SourceTrack:  res.SourceTrack,
			FrozenTrack:  res.FrozenTrack,
			AssetID:      res.AssetID,
			ClipID:       res.ClipID,
			ScoreWritten: &written,
			Diff:         res.Diff,
		}
		if err := writeAgentJSON(stdout, doc); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "unfroze %s (removed %s, written=%t)\n", res.SourceTrack, res.FrozenTrack, res.ScoreWritten)
	if !res.ScoreWritten && res.Diff != "" {
		fmt.Fprint(stdout, res.Diff)
	}
	return 0
}

func writePluginError(asJSON bool, stdout, stderr io.Writer, exitCode int, errCode, message string) int {
	if asJSON {
		_ = writeAgentJSON(stdout, pluginDocument{
			Schema: pluginSchema,
			Error:  &jsonError{Code: errCode, Message: message},
		})
	}
	fmt.Fprintln(stderr, message)
	return exitCode
}
