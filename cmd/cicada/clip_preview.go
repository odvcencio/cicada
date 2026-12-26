package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"m31labs.dev/cicada/host/audition"
	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/internal/warp"
)

const clipPreviewSchema = "cicada.clip_preview.v1"

type clipPreviewInput struct {
	Clip           string `json:"clip"`
	Revision       string `json:"revision"`
	SourceRevision string `json:"source_revision"`
	Map            string `json:"map"`
	FromFrame      int64  `json:"from_frame"`
}

type clipPreviewDocument struct {
	Schema         string              `json:"schema"`
	OK             bool                `json:"ok"`
	Clip           string              `json:"clip"`
	Revision       string              `json:"revision,omitempty"`
	SourceRevision string              `json:"source_revision,omitempty"`
	Rate           int                 `json:"rate_hz,omitempty"`
	SourceFrame    int64               `json:"from_frame"`
	PlaybackFrame  int64               `json:"playback_frame"`
	Frames         int64               `json:"frames"`
	Output         string              `json:"output,omitempty"`
	Error          *clipNormalizeError `json:"error,omitempty"`
}

// A preview is dry, before fades, gain and mixer effects. Both versions start
// at the same source position, even when moving an attack changes its time.
func previewClip(ctx context.Context, path string, in clipPreviewInput) (clipPreviewDocument, audition.Audio) {
	d := clipPreviewDocument{Schema: clipPreviewSchema, Clip: in.Clip, SourceFrame: in.FromFrame}
	fail := func(code, message string) (clipPreviewDocument, audition.Audio) {
		d.Error = &clipNormalizeError{Code: code, Message: message}
		return d, audition.Audio{}
	}
	src, problem := inspectClip(path, in.Clip)
	if problem != nil {
		return fail(problem.Code, problem.Message)
	}
	d.Revision, d.SourceRevision = src.revision, src.sourceRevision
	if (in.Revision != "" && in.Revision != d.Revision) || (in.SourceRevision != "" && in.SourceRevision != d.SourceRevision) {
		return fail("revision_mismatch", "The score changed. Refresh the clip before previewing.")
	}
	c, a := src.clip, src.asset
	frames := c.EndFrame - c.StartFrame
	if in.FromFrame < 0 || in.FromFrame >= frames {
		return fail("position", "choose a source frame inside the clip")
	}
	text := in.Map
	if text == "" {
		text = c.Warp
	} else if text == "off" {
		text = ""
	}
	m, err := warp.Parse(text, frames)
	if err != nil {
		return fail("invalid_map", err.Error())
	}
	d.PlaybackFrame = m.Frame(in.FromFrame)
	d.Rate = a.RateHz
	d.Frames = min(int64(d.Rate*8), m.Duration()-d.PlaybackFrame)
	if d.Frames <= 0 {
		return fail("position", "the selected frame maps to the end of the clip")
	}
	if d.Rate < 8000 || d.Rate > 192000 {
		return fail("rate", "clip previews support 8 to 192 kHz")
	}
	stream, err := sampleasset.OpenStream(src.inspection.root(path), a)
	if err != nil {
		return fail("asset", err.Error())
	}
	defer stream.Close()
	out := audition.Audio{Rate: d.Rate, Left: make([]float32, d.Frames), Right: make([]float32, d.Frames)}
	err = elastic.WarpWindow(ctx, d.Rate, m, d.PlaybackFrame, d.PlaybackFrame+d.Frames, stream.RegionReader(c), func(_ context.Context, at int64, l, r []float32) error {
		copy(out.Left[at-d.PlaybackFrame:], l)
		copy(out.Right[at-d.PlaybackFrame:], r)
		return nil
	})
	if err != nil {
		return fail("render", err.Error())
	}
	d.OK = true
	return d, out
}

func (s *studio) clipPreview(w http.ResponseWriter, r *http.Request) {
	var in clipPreviewInput
	if !decodeBrowserJSON(w, r, 256<<10, &in, "invalid_preview") {
		return
	}
	if in.Revision == "" || in.SourceRevision == "" {
		browserCommandError(w, http.StatusBadRequest, "missing_revision", "Preview needs the score and project revisions.")
		return
	}
	doc, audio := previewClip(r.Context(), s.path, in)
	if !doc.OK {
		status := http.StatusUnprocessableEntity
		if doc.Error.Code == "revision_mismatch" {
			status = http.StatusConflict
		}
		browserCommandError(w, status, doc.Error.Code, doc.Error.Message)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.FormatInt(44+8*doc.Frames, 10))
	w.Header().Set("Cache-Control", "no-store")
	_ = audio.WriteWAV(w)
}

func clipPreviewCommand(args []string, stdout, stderr io.Writer) int {
	var in clipPreviewInput
	var output string
	var names []string
	report := func(d clipPreviewDocument, code int) int {
		if hasJSONFlag(args) {
			if err := writeAgentJSON(stdout, d); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
		} else if d.Error != nil {
			fmt.Fprintln(stderr, d.Error.Message)
		} else {
			fmt.Fprintf(stdout, "%s · %d frames at %d Hz · %s\n", d.Clip, d.Frames, d.Rate, d.Output)
		}
		return code
	}
	usage := func(message string) int {
		return report(clipPreviewDocument{Schema: clipPreviewSchema, Error: &clipNormalizeError{Code: "usage", Message: message}}, 2)
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		key, value, eq := strings.Cut(arg, "=")
		switch key {
		case "--json":
			if eq {
				return usage("--json takes no value")
			}
		case "--map", "--from-frame", "-o", "--output":
			if !eq {
				i++
				if i >= len(args) {
					return usage(key + " needs a value")
				}
				value = args[i]
			}
			if value == "" {
				return usage(key + " needs a value")
			}
			switch key {
			case "--map":
				in.Map = value
			case "--from-frame":
				n, err := strconv.ParseInt(value, 10, 64)
				if err != nil || n < 0 {
					return usage("from-frame must be a nonnegative integer")
				}
				in.FromFrame = n
			default:
				output = value
			}
		default:
			if strings.HasPrefix(arg, "-") {
				return usage("unknown option " + arg)
			}
			names = append(names, arg)
		}
	}
	if len(names) != 2 || !strings.EqualFold(filepath.Ext(output), ".wav") {
		return usage("usage: cicada clip preview <score.cicada> <clip> -o <new.wav> [--map pairs|off] [--from-frame N] [--json]")
	}
	in.Clip = names[1]
	doc, audio := previewClip(context.Background(), names[0], in)
	if !doc.OK {
		return report(doc, 1)
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		err = audio.WriteWAV(file)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(output)
		}
	}
	if err != nil {
		doc.OK = false
		doc.Error = &clipNormalizeError{Code: "output", Message: err.Error()}
		return report(doc, 1)
	}
	doc.Output = output
	return report(doc, 0)
}
