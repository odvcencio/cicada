package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mewkiz/flac"
	"m31labs.dev/cicada/internal/delivery"
	"m31labs.dev/cicada/render"
)

// cic25RenderJSON runs a render command as renderJSONMain does and returns
// the raw document, so fields this lane adds (delivery) can be asserted
// without another test's result struct.
func cic25RenderJSON(t *testing.T, command, score string, args ...string) (map[string]any, int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := renderJSONMain(command, append([]string{score}, append(args, "--json")...), &stdout, &stderr)
	var doc map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("%s --json stdout is not one JSON document: %v\n%s", command, err, stdout.String())
	}
	return doc, code, stderr.String()
}

func cic25Delivery(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	d, _ := doc["delivery"].(map[string]any)
	if d == nil {
		t.Fatalf("no delivery report in document: %v", doc)
	}
	return d
}

func cic25ErrorCode(t *testing.T, doc map[string]any) string {
	t.Helper()
	e, _ := doc["error"].(map[string]any)
	if e == nil {
		t.Fatalf("no error in document: %v", doc)
	}
	code, _ := e["code"].(string)
	return code
}

func cic25SwapSeams(t *testing.T) {
	t.Helper()
	flacFn, bwfFn, chmodFn := deliveryTranscodeWAVToFLAC, deliveryInsertBWF, deliveryChmod
	t.Cleanup(func() {
		deliveryTranscodeWAVToFLAC, deliveryInsertBWF, deliveryChmod = flacFn, bwfFn, chmodFn
	})
}

// CIC-25 (AGENTS-06): a delivery failure during a loudness shortfall is
// reported independently of the shortfall, with the state the disk shows:
// unpublished (nothing new published, an old destination preserved),
// published_with_error (the file is there, its bookkeeping failed) or
// withheld (no file by policy).
func TestCIC25ShortfallWithDeliveryFailures(t *testing.T) {
	shortfall := []string{"--bars", "2", "--tail", "0.5s", "--bits", "16", "--loudness", "-14", "--true-peak-max", "-30"}
	sentinel := func(t *testing.T, out string) {
		t.Helper()
		if err := os.WriteFile(out, []byte("old destination"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	preserved := func(t *testing.T, out string) {
		t.Helper()
		data, err := os.ReadFile(out)
		if err != nil || string(data) != "old destination" {
			t.Fatalf("destination = %q, %v; want the old file preserved", data, err)
		}
	}

	t.Run("flac encode failure is unpublished", func(t *testing.T) {
		cic25SwapSeams(t)
		deliveryTranscodeWAVToFLAC = func(wav, flacPath string, tags delivery.Tags) error {
			return errors.New("injected encode failure")
		}
		dir := t.TempDir()
		out := filepath.Join(dir, "short.flac")
		sentinel(t, out)
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, append([]string{"-o", out}, shortfall...)...)
		if code != 1 || !strings.Contains(cic25ErrorCode(t, doc), "shortfall") {
			t.Fatalf("code %d error %v, want the shortfall preserved as primary", code, doc["error"])
		}
		d := cic25Delivery(t, doc)
		if d["status"] != "unpublished" || d["stage"] != "flac_encode" || d["path"] != out || !strings.Contains(d["error"].(string), "injected encode failure") {
			t.Fatalf("delivery %v, want unpublished flac_encode at %s with the injected error", d, out)
		}
		if outs, _ := doc["outputs"].([]any); len(outs) != 0 {
			t.Fatalf("outputs %v, want none listed for an unpublished file", outs)
		}
		if loud, _ := doc["loudness"].(map[string]any); loud == nil || loud["target_met"] != false {
			t.Fatalf("loudness result lost or met: %v", loud)
		}
		preserved(t, out)
		noTemporaryFiles(t, dir)
	})

	t.Run("metadata failure is unpublished", func(t *testing.T) {
		cic25SwapSeams(t)
		deliveryInsertBWF = func(src, dst string, m delivery.BWFMeta) error {
			return errors.New("injected metadata failure")
		}
		dir := t.TempDir()
		out := filepath.Join(dir, "short.wav")
		sentinel(t, out)
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, append([]string{"-o", out, "--meta", "title=Best"}, shortfall...)...)
		if code != 1 || !strings.Contains(cic25ErrorCode(t, doc), "shortfall") {
			t.Fatalf("code %d error %v", code, doc["error"])
		}
		d := cic25Delivery(t, doc)
		if d["status"] != "unpublished" || d["stage"] != "metadata" || !strings.Contains(d["error"].(string), "injected metadata failure") {
			t.Fatalf("delivery %v, want unpublished metadata with the injected error", d)
		}
		if outs, _ := doc["outputs"].([]any); len(outs) != 0 {
			t.Fatalf("outputs %v, want none", outs)
		}
		preserved(t, out)
		noTemporaryFiles(t, dir)
	})

	t.Run("rename failure is unpublished", func(t *testing.T) {
		cic25SwapSeams(t)
		deliveryTranscodeWAVToFLAC = func(wav, flacPath string, tags delivery.Tags) error {
			return &os.LinkError{Op: "rename", Old: wav + ".tmp", New: flacPath, Err: errors.New("injected rename failure")}
		}
		dir := t.TempDir()
		out := filepath.Join(dir, "short.flac")
		sentinel(t, out)
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, append([]string{"-o", out}, shortfall...)...)
		if code != 1 || !strings.Contains(cic25ErrorCode(t, doc), "shortfall") {
			t.Fatalf("code %d error %v", code, doc["error"])
		}
		d := cic25Delivery(t, doc)
		if d["status"] != "unpublished" || d["stage"] != "rename" || !strings.Contains(d["error"].(string), "injected rename failure") {
			t.Fatalf("delivery %v, want unpublished rename with the injected error", d)
		}
		preserved(t, out)
		noTemporaryFiles(t, dir)
	})

	t.Run("permission failure after publish is published_with_error", func(t *testing.T) {
		cic25SwapSeams(t)
		deliveryChmod = func(path string, mode os.FileMode) error {
			return errors.New("injected permission failure")
		}
		dir := t.TempDir()
		out := filepath.Join(dir, "short.flac")
		sentinel(t, out)
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, append([]string{"-o", out}, shortfall...)...)
		if code != 1 || !strings.Contains(cic25ErrorCode(t, doc), "shortfall") {
			t.Fatalf("code %d error %v, want the shortfall preserved as primary", code, doc["error"])
		}
		d := cic25Delivery(t, doc)
		if d["status"] != "published_with_error" || d["stage"] != "permission" || !strings.Contains(d["error"].(string), "injected permission failure") {
			t.Fatalf("delivery %v, want published_with_error at permission with the injected error", d)
		}
		outs, _ := doc["outputs"].([]any)
		if len(outs) != 1 || outs[0].(map[string]any)["path"] != out {
			t.Fatalf("outputs %v, want the published file listed", outs)
		}
		stream, err := flac.Open(out)
		if err != nil {
			t.Fatalf("published file does not decode: %v", err)
		}
		stream.Close()
		data, err := os.ReadFile(out)
		if err != nil || string(data) == "old destination" {
			t.Fatalf("destination %q, %v; want the new file published", data, err)
		}
		noTemporaryFiles(t, dir)
	})

	t.Run("successful delivery is published", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "ok.flac")
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, "-o", out, "--bars", "1", "--tail", "0.2s", "--bits", "16")
		if code != 0 || doc["ok"] != true {
			t.Fatalf("code %d doc %v", code, doc)
		}
		d := cic25Delivery(t, doc)
		if d["status"] != "published" || d["path"] != out {
			t.Fatalf("delivery %v, want published at %s", d, out)
		}
	})

	t.Run("true peak over ceiling is withheld", func(t *testing.T) {
		// A gain the passes cannot apply (the export-safety seam) leaves
		// the best pass over its ceiling: no file by policy.
		ignoreGain(t)
		score := writeSafetyScore(t, exportSafetyHotScore)
		dir := t.TempDir()
		out := filepath.Join(dir, "held.wav")
		doc, code, _ := cic25RenderJSON(t, "render", score, "-o", out, "--loudness", "-14", "--true-peak-max", "-1", "--bars", "4", "--tail", "1s")
		if code != 1 || cic25ErrorCode(t, doc) != "true_peak_over_ceiling" {
			t.Fatalf("code %d error %v", code, doc["error"])
		}
		d := cic25Delivery(t, doc)
		if d["status"] != "withheld" || d["path"] != out {
			t.Fatalf("delivery %v, want withheld at %s", d, out)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("withheld file exists on disk: %v", err)
		}
		noTemporaryFiles(t, dir)
	})
}

// The text path carries both failures in the returned error, so the caller
// prints the shortfall and the delivery failure instead of only one.
func TestCIC25ShortfallWithDeliveryFailureTextPath(t *testing.T) {
	cic25SwapSeams(t)
	deliveryTranscodeWAVToFLAC = func(wav, flacPath string, tags delivery.Tags) error {
		return errors.New("injected encode failure")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "short.flac")
	if err := os.WriteFile(out, []byte("old destination"), 0o644); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = writer
	target := &renderTargetOptions{LoudnessTarget: -14, TruePeakMaxDBTP: -30, Tolerance: 0.5, Loudness: true, MaxLimiterReductionDB: 12, MaxInputGainDB: 24, ExplicitMaxInputGain: true}
	renderErr := renderFileDelivery(mustScore(t, firstSong), out, render.Options{SampleRate: 48000, Bits: 16, Bars: 2, TailSec: 0.5, Block: 4096}, target, deliveryRequest{})
	os.Stdout = stdout
	writer.Close()
	io.ReadAll(reader)
	var shortfall *loudnessShortfallError
	if renderErr == nil || !errors.As(renderErr, &shortfall) {
		t.Fatalf("want the shortfall preserved, got %v", renderErr)
	}
	var failure *deliveryFailureError
	if !errors.As(renderErr, &failure) {
		t.Fatalf("want the delivery failure preserved beside the shortfall, got %v", renderErr)
	}
	if failure.Stage != "flac_encode" || failure.Status() != "unpublished" {
		t.Fatalf("delivery failure %+v, want unpublished flac_encode", failure)
	}
	if !strings.Contains(renderErr.Error(), "injected encode failure") || !strings.Contains(renderErr.Error(), shortfall.message) {
		t.Fatalf("combined error %q carries neither both messages", renderErr.Error())
	}
	data, err := os.ReadFile(out)
	if err != nil || string(data) != "old destination" {
		t.Fatalf("destination = %q, %v; want preserved", data, err)
	}
	noTemporaryFiles(t, dir)
}

// CIC-25 (AGENTS-05) through MCP: an explicit normalize=false reaches the
// render (an export that normalizes does not win), and an explicit
// loudness_tolerance reaches the search and its report.
func TestCIC25MCPNormalizeFalseAndTolerance(t *testing.T) {
	dir := t.TempDir()
	source, err := os.ReadFile(firstSong)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.cicada"), append(source, []byte("\nexport normcheck { normalize = on }\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	render := func(args string) (map[string]any, bool) {
		t.Helper()
		got, isErr := mcpRender(json.RawMessage(args))
		raw, ok := got.(json.RawMessage)
		if !ok {
			t.Fatalf("mcp render returned %T %v", got, got)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("mcp render document: %v (%s)", err, raw)
		}
		return doc, isErr
	}
	doc, isErr := render(`{"score":"main.cicada","output":"off.wav","export":"normcheck","normalize":false,"bars":1,"tail":"0.2s"}`)
	if isErr || doc["ok"] != true {
		t.Fatalf("normalize:false render: err %v doc %v", isErr, doc)
	}
	if _, present := doc["normalize"]; present {
		t.Errorf("normalize:false was dropped; document reports %v", doc["normalize"])
	}
	doc, isErr = render(`{"score":"main.cicada","output":"on.wav","export":"normcheck","normalize":true,"bars":1,"tail":"0.2s"}`)
	if isErr || doc["ok"] != true {
		t.Fatalf("normalize:true render: err %v doc %v", isErr, doc)
	}
	if norm, _ := doc["normalize"].(map[string]any); norm == nil || norm["applied"] != true {
		t.Errorf("normalize:true not applied: %v", doc["normalize"])
	}
	doc, _ = render(`{"score":"main.cicada","output":"tol.wav","export":"atsc-a85","loudness_tolerance":1.5,"bars":1,"tail":"0.2s"}`)
	loud, _ := doc["loudness"].(map[string]any)
	if loud == nil || loud["tolerance_lu"] != 1.5 {
		t.Errorf("loudness_tolerance 1.5 not effective through MCP: %v (doc error %v)", loud, doc["error"])
	}
}

// CIC-25b finding 2: a true-peak-only render is withheld only when the
// ceiling itself failed. A bad macro or an unwritable folder is an
// unpublished render (stage render), not a policy verdict.
func TestCIC25BTruePeakWithheldOnlyForCeiling(t *testing.T) {
	assertUnpublishedRender := func(t *testing.T, doc map[string]any) {
		t.Helper()
		d := cic25Delivery(t, doc)
		if d["status"] != "unpublished" || d["stage"] != "render" {
			t.Fatalf("delivery %v, want unpublished at stage render (not withheld)", d)
		}
		if _, present := d["error"]; present {
			t.Fatalf("delivery %v, want no delivery error for a render-stage failure; the top-level error says why", d)
		}
	}
	t.Run("bad macro with true-peak-max", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "x.wav")
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, "-o", out, "--bars", "1", "--tail", "0.2s", "--true-peak-max", "-1", "--macro", "nosuch=0.5")
		if code != 1 {
			t.Fatalf("code %d doc %v", code, doc)
		}
		assertUnpublishedRender(t, doc)
	})
	t.Run("bad macro with export cd", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "x.wav")
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, "-o", out, "--bars", "1", "--tail", "0.2s", "--export", "cd", "--macro", "nosuch=0.5")
		if code != 1 {
			t.Fatalf("code %d doc %v", code, doc)
		}
		assertUnpublishedRender(t, doc)
	})
	t.Run("read-only folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		dir := t.TempDir()
		ro := filepath.Join(dir, "ro")
		if err := os.Mkdir(ro, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(ro, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(ro, 0o755) })
		out := filepath.Join(ro, "x.wav")
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, "-o", out, "--bars", "1", "--tail", "0.2s", "--true-peak-max", "-1")
		if code != 1 {
			t.Fatalf("code %d doc %v", code, doc)
		}
		assertUnpublishedRender(t, doc)
	})
}

// CIC-25b finding 6: a withheld render writes nothing new, and a file
// already at the path is left as it was.
func TestCIC25BWithheldKeepsExistingBytes(t *testing.T) {
	ignoreGain(t)
	score := writeSafetyScore(t, exportSafetyHotScore)
	dir := t.TempDir()
	out := filepath.Join(dir, "held.wav")
	if err := os.WriteFile(out, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, code, _ := cic25RenderJSON(t, "render", score, "-o", out, "--true-peak-max", "-1", "--bars", "4", "--tail", "1s")
	if code != 1 || cic25ErrorCode(t, doc) != "true_peak_over_ceiling" {
		t.Fatalf("code %d error %v", code, doc["error"])
	}
	d := cic25Delivery(t, doc)
	if d["status"] != "withheld" || d["path"] != out {
		t.Fatalf("delivery %v, want withheld at %s", d, out)
	}
	data, err := os.ReadFile(out)
	if err != nil || string(data) != "old" {
		t.Fatalf("held file = %q, %v; want the old bytes preserved", data, err)
	}
	noTemporaryFiles(t, dir)
}

// CIC-25b finding 5: every render --json that names an output reports
// delivery, in every format; stems and usage errors do not.
func TestCIC25BDeliveryForEveryRender(t *testing.T) {
	t.Run("plain wav success is published", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "plain.wav")
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, "-o", out, "--bars", "1", "--tail", "0.2s")
		if code != 0 || doc["ok"] != true {
			t.Fatalf("code %d doc %v", code, doc)
		}
		d := cic25Delivery(t, doc)
		if d["status"] != "published" || d["path"] != out {
			t.Fatalf("delivery %v, want published at %s", d, out)
		}
		if _, present := d["stage"]; present {
			t.Fatalf("delivery %v, want no stage for a published file", d)
		}
		if _, present := d["error"]; present {
			t.Fatalf("delivery %v, want no error for a published file", d)
		}
	})
	t.Run("flac render failure is unpublished at render stage", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "bad.flac")
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, "-o", out, "--bars", "1", "--tail", "0.2s", "--macro", "nosuch=0.5")
		if code != 1 {
			t.Fatalf("code %d doc %v", code, doc)
		}
		d := cic25Delivery(t, doc)
		if d["status"] != "unpublished" || d["stage"] != "render" || d["path"] != out {
			t.Fatalf("delivery %v, want unpublished render at %s", d, out)
		}
		if outs, _ := doc["outputs"].([]any); len(outs) != 0 {
			t.Fatalf("outputs %v, want none", outs)
		}
		noTemporaryFiles(t, dir)
	})
	t.Run("stems has no delivery", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "stems")
		doc, code, _ := cic25RenderJSON(t, "stems", firstSong, "-o", out, "--bars", "1", "--tail", "0.2s")
		if code != 0 {
			t.Fatalf("code %d doc %v", code, doc)
		}
		if _, present := doc["delivery"]; present {
			t.Fatalf("stems document carries delivery %v, want none", doc["delivery"])
		}
	})
}

// CIC-25b findings 3/4: the tolerance range is checked only where it can
// matter (a loudness target or an export), and the refusal names the flag
// and its range.
func TestCIC25BToleranceRangeOnlyWhereItMatters(t *testing.T) {
	refused := []struct {
		name string
		args []string
		bits int
	}{
		{"loudness target, too large", []string{"-o", "out.wav", "--loudness", "-14", "--loudness-tolerance", "11"}, 24},
		{"loudness target, negative", []string{"-o", "out.wav", "--loudness", "-14", "--loudness-tolerance", "-1"}, 24},
		{"export streaming, negative", []string{"-o", "out.wav", "--export", "streaming", "--loudness-tolerance", "-1"}, 24},
		{"export cd, too large", []string{"-o", "out.wav", "--export", "cd", "--loudness-tolerance", "11"}, 24},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			var warning bytes.Buffer
			_, _, _, err := parseRenderArgs(tc.args, tc.bits, &warning)
			if err == nil {
				t.Fatalf("%v accepted, want a refusal naming --loudness-tolerance and 0 to 10 LU", tc.args)
			}
			if !strings.Contains(err.Error(), "--loudness-tolerance takes 0 to 10 LU") {
				t.Fatalf("error %q does not name the flag and its range", err)
			}
		})
	}
	accepted := []struct {
		name string
		args []string
		bits int
	}{
		{"true-peak only, too large", []string{"-o", "out.wav", "--true-peak-max", "-1", "--loudness-tolerance", "11"}, 24},
		{"no target, negative", []string{"-o", "out.wav", "--loudness-tolerance", "-1"}, 24},
		{"stems no target, too large", []string{"-o", "stems", "--loudness-tolerance", "20"}, 32},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			var warning bytes.Buffer
			if _, _, _, err := parseRenderArgs(tc.args, tc.bits, &warning); err != nil {
				t.Fatalf("%v refused: %v, want HEAD behaviour (accepted)", tc.args, err)
			}
		})
	}
	var warning bytes.Buffer
	if _, _, _, err := parseRenderArgs([]string{"-o", "stems", "--loudness-tolerance", "20"}, 32, &warning); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warning.String(), "--loudness-tolerance has no effect") {
		t.Fatalf("stems warning %q, want the no-effect warning", warning.String())
	}
}

// The text path prints the tolerance refusal as well as the usage line.
// renderArgsDelivery exits the process, so this runs in a child.
func TestCIC25BToleranceRefusalTextPath(t *testing.T) {
	if os.Getenv("CIC25B_TOL_CHILD") == "1" {
		renderArgsDelivery([]string{"-o", "out.wav", "--loudness", "-14", "--loudness-tolerance", "11"}, 24)
		return
	}
	child := exec.Command(os.Args[0], "-test.run=^TestCIC25BToleranceRefusalTextPath$")
	child.Env = append(os.Environ(), "CIC25B_TOL_CHILD=1")
	output, err := child.CombinedOutput()
	status := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		status = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	if status != 2 {
		t.Fatalf("exit status %d, want 2:\n%s", status, output)
	}
	if !strings.Contains(string(output), "--loudness-tolerance takes 0 to 10 LU, got 11") {
		t.Fatalf("text output does not name the flag and range:\n%s", output)
	}
	if !strings.Contains(string(output), "usage:") {
		t.Fatalf("text output lost the usage line:\n%s", output)
	}
}

// CIC-25b finding 3 over --json and MCP, and in the MCP render schema.
func TestCIC25BToleranceMessageJSONAndMCP(t *testing.T) {
	t.Run("json refusal names flag and range, no delivery", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "x.wav")
		doc, code, _ := cic25RenderJSON(t, "render", firstSong, "-o", out, "--loudness", "-14", "--loudness-tolerance", "11")
		if code != 2 || cic25ErrorCode(t, doc) != "usage" {
			t.Fatalf("code %d error %v, want usage exit 2", code, doc["error"])
		}
		msg := doc["error"].(map[string]any)["message"].(string)
		if !strings.Contains(msg, "--loudness-tolerance takes 0 to 10 LU, got 11") {
			t.Fatalf("message %q does not name the flag and range", msg)
		}
		if _, present := doc["delivery"]; present {
			t.Fatalf("usage error carries delivery %v, want none", doc["delivery"])
		}
	})
	t.Run("mcp schema states the range", func(t *testing.T) {
		for _, tool := range mcpTools() {
			if tool.Name != "render" {
				continue
			}
			var schema struct {
				Properties map[string]struct {
					Minimum     *float64 `json:"minimum"`
					Maximum     *float64 `json:"maximum"`
					Description string   `json:"description"`
				} `json:"properties"`
			}
			if err := json.Unmarshal([]byte(tool.InputSchema), &schema); err != nil {
				t.Fatal(err)
			}
			prop, ok := schema.Properties["loudness_tolerance"]
			if !ok || prop.Minimum == nil || *prop.Minimum != 0 || prop.Maximum == nil || *prop.Maximum != 10 {
				t.Fatalf("loudness_tolerance schema %+v, want minimum 0 maximum 10", prop)
			}
			if !strings.Contains(prop.Description, "loudness tolerance in LU") || !strings.Contains(prop.Description, "explicit 0 is kept") {
				t.Fatalf("loudness_tolerance description %q, want range description keeping an explicit 0", prop.Description)
			}
			return
		}
		t.Fatal("no render tool in the MCP tool list")
	})
	t.Run("mcp refusal names flag and range", func(t *testing.T) {
		dir := t.TempDir()
		source, err := os.ReadFile(firstSong)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.cicada"), source, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		got, isErr := mcpRender(json.RawMessage(`{"score":"main.cicada","output":"x.wav","loudness":-14,"loudness_tolerance":11}`))
		if !isErr {
			t.Fatalf("mcp render with tolerance 11 accepted: %v", got)
		}
		raw, ok := got.(json.RawMessage)
		if !ok {
			t.Fatalf("mcp render returned %T %v", got, got)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("mcp refusal document: %v (%s)", err, raw)
		}
		e, _ := doc["error"].(map[string]any)
		if e == nil || e["code"] != "usage" || !strings.Contains(e["message"].(string), "--loudness-tolerance takes 0 to 10 LU, got 11") {
			t.Fatalf("mcp refusal %v, want usage naming the flag and range", doc)
		}
	})
}

// TestCIC25CPlainWAVDescribeFailureIsPublishedWithError: a plain .wav is
// rendered straight to its output, so when reading it back fails the new
// file is already in place, and the report must not say that nothing new
// reached the path.
func TestCIC25CPlainWAVDescribeFailureIsPublishedWithError(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "plain.wav")
	old := []byte("old")
	if err := os.WriteFile(out, old, 0o644); err != nil {
		t.Fatal(err)
	}
	previous := describeRenderedWAV
	describeRenderedWAV = func(string, string) (renderOutputJSON, error) {
		return renderOutputJSON{}, errors.New("cannot read the WAV header")
	}
	t.Cleanup(func() { describeRenderedWAV = previous })

	doc, code, _ := cic25RenderJSON(t, "render", firstSong, "-o", out, "--bars", "1", "--tail", "0.2s")
	if code != 1 {
		t.Fatalf("code %d doc %v, want 1", code, doc)
	}
	d := cic25Delivery(t, doc)
	if d["status"] != "published_with_error" || d["stage"] != "metadata" || d["path"] != out || d["error"] != "cannot read the WAV header" {
		t.Fatalf("delivery %v, want published_with_error at metadata for %s", d, out)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, old) || len(got) < 44 {
		t.Fatalf("output holds %d bytes, want the new render in place", len(got))
	}
}
