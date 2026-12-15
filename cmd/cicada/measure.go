package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/delivery"
	"m31labs.dev/cicada/internal/wavmeter"
)

const measureUsage = "usage: cicada measure <file>... [--json] [--lufs T] [--lufs-tolerance 0.5] [--true-peak-max X] [--burst-max dB] [--mono-loss-max dB] [--preset name]"

// measureCheck is one pass or fail test of a measured value against a limit.
type measureCheck struct {
	Name  string   `json:"name"`
	Value *float64 `json:"value"`
	Limit float64  `json:"limit"`
	// Tolerance is the effective loudness tolerance of an integrated_lufs
	// check, after explicit, preset and default resolution. It is absent
	// on every other check.
	Tolerance *float64 `json:"tolerance,omitempty"`
	Pass      bool     `json:"pass"`
}

type measureFile struct {
	wavmeter.Report
	Checks []measureCheck `json:"checks,omitempty"`
}

type measureDocument struct {
	Schema string        `json:"schema"`
	OK     bool          `json:"ok"`
	Files  []measureFile `json:"files"`
	Error  *jsonError    `json:"error,omitempty"`
}

// measureCommand measures WAV and FLAC files of any origin. It returns 0 when
// every file is measured and every check passes, 1 when a file fails or a
// check fails, and 2 for a usage error.
func measureCommand(args []string, stdout, stderr io.Writer) int {
	var files []string
	asJSON := false
	var lufs, truePeakMax, burstMax, monoLossMax *float64
	tolerance := 0.5
	toleranceSet := false
	var preset *delivery.Preset
	usage := func(message string) int {
		if asJSON {
			doc := measureDocument{Schema: wavmeter.Schema, Files: []measureFile{}, Error: &jsonError{Code: "usage", Message: message}}
			writeMeasureJSON(stdout, doc)
		}
		fmt.Fprintln(stderr, message)
		fmt.Fprintln(stderr, measureUsage)
		return 2
	}
	for _, arg := range args {
		if arg == "--json" || arg == "--json=true" {
			asJSON = true
		}
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--json" || arg == "--json=true" {
			continue
		}
		if !strings.HasPrefix(arg, "--") {
			files = append(files, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		if name == "--preset" {
			if !hasValue {
				if i+1 >= len(args) {
					return usage("--preset needs a name; the presets are " + builtinExportNames())
				}
				i++
				value = args[i]
			}
			found, ok := delivery.Presets[value]
			if !ok {
				return usage(fmt.Sprintf("--preset %q is not a preset; the presets are %s", value, builtinExportNames()))
			}
			preset = &found
			continue
		}
		switch name {
		case "--lufs", "--lufs-tolerance", "--true-peak-max", "--burst-max", "--mono-loss-max":
		default:
			return usage("unknown flag " + name)
		}
		if !hasValue {
			if i+1 >= len(args) {
				return usage(name + " needs a number")
			}
			i++
			value = args[i]
		}
		number, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return usage(fmt.Sprintf("%s needs a number, got %q", name, value))
		}
		switch name {
		case "--lufs":
			lufs = &number
		case "--lufs-tolerance":
			if number < 0 {
				return usage("--lufs-tolerance must not be negative")
			}
			tolerance, toleranceSet = number, true
		case "--true-peak-max":
			truePeakMax = &number
		case "--burst-max", "--mono-loss-max":
			if number < 0 {
				return usage(name + " must not be negative")
			}
			if name == "--burst-max" {
				burstMax = &number
			} else {
				monoLossMax = &number
			}
		}
	}
	if len(files) == 0 {
		return usage("measure needs at least one file")
	}
	// Each option resolves independently: --lufs, --lufs-tolerance and
	// --true-peak-max win over the preset's values when supplied (including
	// an explicit tolerance of 0), and the preset fills the rest. In
	// particular the preset tolerance applies whenever a loudness check
	// runs, even when --lufs was supplied explicitly.
	presetFormat := false
	if preset != nil {
		if lufs == nil && preset.LoudnessLUFS != nil {
			target := *preset.LoudnessLUFS
			lufs = &target
		}
		if lufs != nil {
			var explicit *float64
			if toleranceSet {
				v := tolerance
				explicit = &v
			}
			tolerance = delivery.ResolveToleranceLU(explicit, preset)
		}
		if truePeakMax == nil {
			ceiling := preset.TruePeakDBTP
			truePeakMax = &ceiling
		}
		presetFormat = preset.Rate != nil || preset.Bits != nil
	}
	doc := measureDocument{Schema: wavmeter.Schema, OK: true, Files: make([]measureFile, 0, len(files))}
	for _, path := range files {
		report, err := wavmeter.MeasureFile(path)
		entry := measureFile{Report: report}
		if err != nil {
			doc.OK = false
		} else {
			if lufs != nil {
				pass := report.IntegratedLUFS != nil && math.Abs(*report.IntegratedLUFS-*lufs) <= tolerance
				effective := tolerance
				entry.Checks = append(entry.Checks, measureCheck{Name: "integrated_lufs", Value: report.IntegratedLUFS, Limit: *lufs, Tolerance: &effective, Pass: pass})
			}
			if presetFormat {
				if preset.Rate != nil {
					value, limit := float64(report.SampleRate), float64(*preset.Rate)
					entry.Checks = append(entry.Checks, measureCheck{Name: "sample_rate", Value: &value, Limit: limit, Pass: value == limit})
				}
				if preset.Bits != nil {
					value, limit := float64(report.BitDepth), float64(*preset.Bits)
					entry.Checks = append(entry.Checks, measureCheck{Name: "bit_depth", Value: &value, Limit: limit, Pass: value == limit})
				}
			}
			ceiling := func(name string, value, limit *float64) {
				if limit != nil {
					entry.Checks = append(entry.Checks, measureCheck{Name: name, Value: value, Limit: *limit, Pass: value != nil && *value <= *limit})
				}
			}
			ceiling("true_peak_dbtp", report.TruePeakDBTP, truePeakMax)
			ceiling("max_burst_db", report.MaxBurstDB, burstMax)
			ceiling("max_mono_loss_db", report.MaxMonoLossDB, monoLossMax)
			for _, c := range entry.Checks {
				if !c.Pass {
					doc.OK = false
				}
			}
		}
		doc.Files = append(doc.Files, entry)
	}
	if asJSON {
		if err := writeMeasureJSON(stdout, doc); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	} else {
		writeMeasureText(stdout, doc)
	}
	if !doc.OK {
		return 1
	}
	return 0
}

func writeMeasureJSON(w io.Writer, doc measureDocument) error {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	documentWritten.Store(true)
	recordDocumentError(data)
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

func measureValue(v *float64, unit string) string {
	if v == nil {
		return "n/a"
	}
	return strconv.FormatFloat(math.Round(*v*100)/100, 'f', 2, 64) + " " + unit
}

func writeMeasureText(w io.Writer, doc measureDocument) {
	for _, f := range doc.Files {
		fmt.Fprintf(w, "%s\n", f.Path)
		if f.Error != nil {
			fmt.Fprintf(w, "  error %s: %s\n", f.Error.Code, f.Error.Message)
			continue
		}
		fmt.Fprintf(w, "  %s %s, %d Hz, %d-bit, %d channel(s), %d frames, %.3f s\n", f.Format, f.Encoding, f.SampleRate, f.BitDepth, f.Channels, *f.Frames, *f.DurationSeconds)
		if *f.Silent {
			fmt.Fprintln(w, "  silent: every sample is zero")
		}
		fmt.Fprintf(w, "  integrated   %s\n", measureValue(f.IntegratedLUFS, "LUFS"))
		fmt.Fprintf(w, "  range        %s\n", measureValue(f.LoudnessRangeLU, "LU"))
		fmt.Fprintf(w, "  momentary    %s (max)\n", measureValue(f.MaxMomentaryLUFS, "LUFS"))
		fmt.Fprintf(w, "  short-term   %s (max)\n", measureValue(f.MaxShortTermLUFS, "LUFS"))
		fmt.Fprintf(w, "  true peak    %s\n", measureValue(f.TruePeakDBTP, "dBTP"))
		fmt.Fprintf(w, "  sample peak  %s\n", measureValue(f.SamplePeakDBFS, "dBFS"))
		fmt.Fprintf(w, "  rms          %s\n", measureValue(f.RMSDBFS, "dBFS"))
		fmt.Fprintf(w, "  plr          %s\n", measureValue(f.PLRDB, "dB"))
		fmt.Fprintf(w, "  crest        %s\n", measureValue(f.CrestFactorDB, "dB"))
		for _, peak := range []struct {
			label         string
			db, at, level *float64
		}{{"burst", f.MaxBurstDB, f.BurstAtSeconds, f.BurstRMSDBFS}, {"mono loss", f.MaxMonoLossDB, f.MonoLossAtSeconds, f.MonoLossRMSDBFS}} {
			fmt.Fprintf(w, "  %-13s%s", peak.label, measureValue(peak.db, "dB"))
			if peak.at != nil {
				fmt.Fprintf(w, " at %.2f s (%s RMS)", *peak.at, measureValue(peak.level, "dBFS"))
			}
			fmt.Fprintln(w)
		}
		for ch, dc := range f.DCDBFS {
			fmt.Fprintf(w, "  dc ch%d       %s\n", ch+1, measureValue(dc, "dBFS"))
		}
		fmt.Fprintf(w, "  clipped      %d samples\n", *f.ClippedSamples)
		for _, c := range f.Checks {
			verdict := "pass"
			if !c.Pass {
				verdict = "FAIL"
			}
			toleranceText := ""
			if c.Tolerance != nil {
				toleranceText = fmt.Sprintf(", tolerance %g LU", *c.Tolerance)
			}
			fmt.Fprintf(w, "  check %s: value %s, limit %g%s: %s\n", c.Name, strings.TrimSpace(measureValue(c.Value, "")), c.Limit, toleranceText, verdict)
		}
	}
}
