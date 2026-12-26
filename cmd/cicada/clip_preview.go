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

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/internal/warp"
)

const clipPreviewSchema = "cicada.clip_preview.v1"

type clipPreviewInput struct {
	Link              []string `json:"link,omitempty"`
	Placement         string   `json:"placement,omitempty"`
	Independent       bool     `json:"independent,omitempty"`
	Solo              string   `json:"solo,omitempty"`
	Mix               bool     `json:"mix,omitempty"`
	Clip              string   `json:"clip"`
	Revision          string   `json:"revision"`
	SourceRevision    string   `json:"source_revision"`
	Map               string   `json:"map"`
	FromFrame         int64    `json:"from_frame"`
	FromPlaybackFrame *int64   `json:"from_playback_frame,omitempty"`
	Frames            *int64   `json:"frames,omitempty"`
}

type clipPreviewDocument struct {
	Members        []string            `json:"members,omitempty"`
	Solo           string              `json:"solo,omitempty"`
	Mix            bool                `json:"mix,omitempty"`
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

type clipPreview struct {
	doc    clipPreviewDocument
	header []byte
	points warp.Map
	stream *sampleasset.WarpGroup
	plan   *elastic.WarpPlan
	solo   int
}

// A preview is dry, before fades, gain and mixer effects. Both versions start
// at the same source position, even when moving an attack changes its time.
func previewClip(ctx context.Context, path string, in clipPreviewInput) (clipPreviewDocument, *clipPreview) {
	return previewWithIndex(ctx, path, in, nil)
}

func previewWithIndex(ctx context.Context, path string, in clipPreviewInput, cache *clipTimingCache) (clipPreviewDocument, *clipPreview) {
	d := clipPreviewDocument{Schema: clipPreviewSchema, Clip: in.Clip, SourceFrame: in.FromFrame}
	fail := func(code, message string) (clipPreviewDocument, *clipPreview) {
		d.Error = &clipNormalizeError{Code: code, Message: message}
		return d, nil
	}
	src, problem := inspectClip(ctx, path, in.Clip, cache)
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
	if in.FromPlaybackFrame != nil {
		if in.FromFrame != 0 || *in.FromPlaybackFrame < 0 || *in.FromPlaybackFrame >= m.Duration() {
			return fail("position", "choose one start inside the clip, in source or playback frames")
		}
		d.PlaybackFrame = *in.FromPlaybackFrame
		d.SourceFrame = min(frames-1, m.Source(d.PlaybackFrame))
	}
	if m.Duration() > warp.MaxFrames {
		return fail("region_too_long", "the clip exceeds the maximum playback length")
	}
	d.Frames = m.Duration() - d.PlaybackFrame
	if in.Frames != nil {
		if *in.Frames <= 0 {
			return fail("frames", "preview length must be a positive number of playback frames")
		}
		d.Frames = min(d.Frames, *in.Frames)
	}
	if d.Frames <= 0 {
		return fail("position", "the selected frame maps to the end of the clip")
	}
	if d.Rate < 8000 || d.Rate > 192000 {
		return fail("rate", "clip previews support 8 to 192 kHz")
	}
	header, err := audioasset.FloatWAVHeader(d.Rate, 2, d.Frames)
	if err != nil {
		return fail("frames", err.Error())
	}
	if err = ctx.Err(); err != nil {
		return fail("canceled", err.Error())
	}
	sel, err := src.selectGroup(in.Placement, in.Independent, in.Link)
	if err != nil {
		return fail("link", err.Error())
	}
	if in.Independent != (in.Placement != "") {
		return fail("link", "use placement and independent together for a placement group")
	}
	if in.Mix && (in.Solo != "" || len(sel.names) < 2) {
		return fail("listen", "choose a linked mix or a solo recording")
	}
	solo, err := sel.solo(in.Solo)
	if err != nil {
		return fail("listen", err.Error())
	}
	d.Members, d.Mix = sel.names, in.Mix
	if !d.Mix && len(sel.names) > 0 {
		d.Solo = sel.names[solo]
	}
	stream, err := sampleasset.OpenPreviewGroup(ctx, src.inspection.root(path), sel.inputs, cache.pins())
	if err != nil {
		return fail("asset", err.Error())
	}
	plan, err := cache.prepare(sel.inputs, m)
	if err != nil {
		stream.Close()
		return fail("invalid_map", err.Error())
	}
	d.OK = true
	return d, &clipPreview{doc: d, plan: plan, points: m, stream: stream, header: header, solo: solo}
}

// Delay the header until there is actual audio. A read failure before the
// first block can still return a structured error. After that Content-Length
// lets the client distinguish a failed stream from a complete preview.
type previewSink struct {
	dst     io.Writer
	header  []byte
	started bool
	err     error
}

func (w *previewSink) Write(p []byte) (int, error) {
	if !w.started {
		w.started = true
		n, err := w.dst.Write(w.header)
		if err == nil && n != len(w.header) {
			err = io.ErrShortWrite
		}
		if err != nil {
			w.err = err
			return 0, err
		}
	}
	n, err := w.dst.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	w.err = err
	return n, err
}

func (p *clipPreview) writeWAV(ctx context.Context, dst *previewSink) error {
	dst.header = p.header
	out := audioasset.NewFloatWriter(dst)
	d := p.doc
	tracks := p.stream.Tracks
	if d.Mix {
		previewMix(tracks, out)
	} else {
		tracks[p.solo].Write = func(_ context.Context, _ int64, l, r []float32) error { return out.WriteFrames(l, r) }
	}
	var err error
	from, to := d.PlaybackFrame, d.PlaybackFrame+d.Frames
	switch {
	case p.plan != nil && d.Mix:
		err = p.plan.Render(ctx, from, to, tracks)
	case p.plan != nil:
		err = p.plan.RenderSolo(ctx, from, to, tracks, p.solo)
	case d.Mix:
		err = elastic.WarpGroupWindow(ctx, d.Rate, p.points, from, to, tracks)
	default:
		err = elastic.WarpSoloWindow(ctx, d.Rate, p.points, from, to, tracks, p.solo)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return out.Flush()
}

// Writers receive the same frame range in track order. Sum each block in
// float64 and average before conversion to avoid clipping full-scale inputs.
func previewMix(tracks []elastic.Track, out *audioasset.FloatWriter) {
	var sum []float64
	for i := range tracks {
		tracks[i].Write = func(_ context.Context, _ int64, l, r []float32) error {
			if i == 0 {
				if len(sum) < len(l)*2 {
					sum = make([]float64, len(l)*2)
				}
				for j, v := range l {
					sum[2*j] = float64(v)
					sum[2*j+1] = float64(r[j])
				}
				return nil
			}
			if i == len(tracks)-1 {
				for j, v := range l {
					l[j] = float32((sum[2*j] + float64(v)) / float64(len(tracks)))
					r[j] = float32((sum[2*j+1] + float64(r[j])) / float64(len(tracks)))
				}
				return out.WriteFrames(l, r)
			}
			for j, v := range l {
				sum[2*j] += float64(v)
				sum[2*j+1] += float64(r[j])
			}
			return nil
		}
	}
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
	doc, audio := previewWithIndex(r.Context(), s.path, in, &s.clipTiming)
	if !doc.OK {
		status := http.StatusUnprocessableEntity
		if doc.Error.Code == "revision_mismatch" {
			status = http.StatusConflict
		}
		browserCommandError(w, status, doc.Error.Code, doc.Error.Message)
		return
	}
	defer audio.stream.Close()
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(audio.header))+8*doc.Frames, 10))
	w.Header().Set("Cache-Control", "no-store")
	dst := &previewSink{dst: w}
	if err := audio.writeWAV(r.Context(), dst); err != nil && !dst.started && r.Context().Err() == nil {
		w.Header().Del("Content-Length")
		w.Header().Del("Content-Type")
		browserCommandError(w, http.StatusUnprocessableEntity, "render", err.Error())
	}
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
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		key, value, eq := strings.Cut(arg, "=")
		if key == "-o" {
			key = "--output"
		}
		if strings.HasPrefix(key, "-") {
			if seen[key] && key != "--link" {
				return usage(key + " given more than once")
			}
			seen[key] = true
		}
		switch key {
		case "--json", "--mix", "--independent":
			if eq {
				return usage(key + " takes no value")
			}
			if key == "--mix" {
				in.Mix = true
			}
			if key == "--independent" {
				in.Independent = true
			}
		case "--link", "--placement", "--solo", "--map", "--from-frame", "--from-playback-frame", "--frames", "--output":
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
			case "--link":
				in.Link = append(in.Link, clipLinks(value)...)
			case "--placement":
				in.Placement = value
			case "--solo":
				in.Solo = value
			case "--map":
				in.Map = value
			case "--from-frame", "--from-playback-frame", "--frames":
				n, err := strconv.ParseInt(value, 10, 64)
				if err != nil || n < 0 {
					return usage(key + " must be a nonnegative integer")
				}
				switch key {
				case "--frames":
					if n == 0 {
						return usage("--frames must be positive")
					}
					in.Frames = &n
				case "--from-playback-frame":
					in.FromPlaybackFrame = &n
				default:
					in.FromFrame = n
				}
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
	if in.Mix && in.Solo != "" {
		return usage("choose --mix or --solo")
	}
	if in.Independent != (in.Placement != "") {
		return usage("use --placement id and --independent together for a placement group")
	}
	if seen["--from-frame"] && seen["--from-playback-frame"] {
		return usage("choose --from-frame or --from-playback-frame")
	}
	if len(names) != 2 || !strings.EqualFold(filepath.Ext(output), ".wav") {
		return usage("usage: cicada clip preview <score.cicada> <clip> -o <new.wav> [--map pairs|off] [--from-frame N | --from-playback-frame N] [--frames N] [--link names] [--placement id --independent] [--mix | --solo name] [--json]")
	}
	in.Clip = names[1]
	doc, audio := previewClip(context.Background(), names[0], in)
	if !doc.OK {
		return report(doc, 1)
	}
	defer audio.stream.Close()
	failure := "output"
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		dst := &previewSink{dst: file}
		err = audio.writeWAV(context.Background(), dst)
		if err != nil && dst.err == nil {
			failure = "render"
		}
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(output)
		}
	}
	if err != nil {
		doc.OK = false
		doc.Error = &clipNormalizeError{Code: failure, Message: err.Error()}
		return report(doc, 1)
	}
	doc.Output = output
	return report(doc, 0)
}
