// cicada-clap-freeze renders a score track with a desktop CLAP or VST3 instrument or
// effect through an isolated worker and publishes the resulting portable WAV.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"m31labs.dev/cicada/host/claphost"
)

type paramListFlag []string

func (p *paramListFlag) String() string { return strings.Join(*p, ",") }
func (p *paramListFlag) Set(v string) error {
	*p = append(*p, v)
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "cicada-clap-freeze:", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("cicada-clap-freeze", flag.ContinueOnError)
	track := flags.String("track", "", "score track whose note events or stem drive the plugin")
	plugin := flags.String("plugin", "", "path to a trusted CLAP file or Linux VST3 bundle")
	id := flags.String("id", "", "plugin ID to use when the file contains multiple plugins")
	list := flags.Bool("list", false, "list plugin IDs and features in the given file")
	params := flags.Bool("params", false, "inspect plugin parameter descriptors in the given file")
	effect := flags.Bool("effect", false, "host the plugin as a stereo audio effect instead of an instrument")
	var paramSpecs paramListFlag
	flags.Var(&paramSpecs, "param", "parameter override as id=value (repeatable)")
	state := flags.String("state", "", "optional saved plugin state file")
	wav := flags.String("o", "", "new stereo WAV output path")
	tail := flags.Duration("tail", 2*time.Second, "time to let the plugin ring after the song")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *plugin == "" {
		return fmt.Errorf("choose a trusted plugin with -plugin")
	}
	workerPath, err := claphost.FindWorker("")
	if err != nil {
		return err
	}
	path, err := filepath.Abs(*plugin)
	if err != nil {
		return err
	}
	if *list && *params {
		return fmt.Errorf("use either -list or -params, not both")
	}
	if *list {
		if flags.NArg() != 0 || *track != "" || *wav != "" || *id != "" || *state != "" || *effect || len(paramSpecs) > 0 {
			return fmt.Errorf("list plugins with -list -plugin FILE")
		}
		plugins, pin, err := claphost.ListPlugins(context.Background(), workerPath, path)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(map[string]any{"plugin": path, "plugin_sha256": pin, "plugins": plugins})
	}
	if *params {
		if flags.NArg() != 0 || *track != "" || *wav != "" || *state != "" || *effect || len(paramSpecs) > 0 {
			return fmt.Errorf("inspect parameters with -params -plugin FILE [-id ID]")
		}
		inspected, err := claphost.Inspect(workerPath, path, *id)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(inspected)
	}
	if flags.NArg() != 1 || *track == "" || filepath.Ext(*wav) != ".wav" || *wav == ".wav" || *tail < 0 || *tail > 30*time.Second {
		return fmt.Errorf("use -track TRACK -plugin FILE [-id ID] -o FILE.wav SCORE.cicada and a tail from 0 to 30s")
	}

	var overrides []claphost.ParamOverride
	for _, spec := range paramSpecs {
		ov, err := claphost.ParseParamOverride(spec)
		if err != nil {
			return err
		}
		overrides = append(overrides, ov)
	}

	out, err := filepath.Abs(*wav)
	if err != nil {
		return err
	}
	opts := claphost.FreezeOptions{
		ScorePath:       flags.Arg(0),
		Track:           *track,
		PluginPath:      path,
		PluginID:        *id,
		Params:          overrides,
		StatePath:       *state,
		Tail:            *tail,
		OutWAV:          out,
		WorkerPath:      workerPath,
		SkipScoreUpdate: true,
	}
	var res *claphost.FreezeResult
	if *effect {
		res, err = claphost.FreezeEffect(context.Background(), opts)
	} else {
		res, err = claphost.FreezeInstrument(context.Background(), opts)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"plugin":         res.Plugin,
		"plugin_id":      res.PluginID,
		"plugin_sha256":  res.PluginSHA256,
		"track":          res.SourceTrack,
		"wav":            res.WAV,
		"wav_sha256":     res.WAVSHA256,
		"frames":         res.Frames,
		"rate":           res.Rate,
		"latency_frames": res.LatencyFrames,
		"note_dialect":   res.NoteDialect,
		"state":          res.State,
		"state_sha256":   res.StateSHA256,
	})
}
