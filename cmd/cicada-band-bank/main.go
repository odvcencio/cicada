// cicada-band-bank builds a shared marching-band bank (synthetic battery by
// default, or derived from source packs) and can profile a verified bank
// against the 48 kHz / 128-frame render deadline.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "cicada-band-bank:", err)
		os.Exit(1)
	}
}

type options struct {
	In          string
	Packs       string
	Out         string
	Rate        int
	Taps        int
	KBPS        int
	LoopSeconds float64
	LoudLayer   bool
	FFmpeg      string
	Profile     bool
	Block       int
	Seconds     float64
}

func run(args []string, output, errorsOut io.Writer) error {
	var opts options
	flags := flag.NewFlagSet("cicada-band-bank", flag.ContinueOnError)
	flags.SetOutput(errorsOut)
	flags.StringVar(&opts.In, "in", "", "source packs directory to derive the bank from (empty: built-in synthetic battery; with -profile and no -out: bank to profile)")
	flags.StringVar(&opts.Packs, "packs", "", "folder of source instrument packs for Opus browser bank derivation")
	flags.StringVar(&opts.Out, "out", "", "output bank directory (packs/<name>/ and bank/)")
	flags.IntVar(&opts.Rate, "rate", 48000, "sample rate for the synthetic battery and the profile")
	flags.IntVar(&opts.Taps, "taps", 32, "resampler filter of the band packs when using -packs: 0 (full), 48 or 32")
	flags.IntVar(&opts.KBPS, "kbps", 64, "Opus bit rate in kb/s when using -packs")
	flags.Float64Var(&opts.LoopSeconds, "loop-seconds", 1, "cut each sustain loop to this many seconds when using -packs (0 keeps the recorded loop)")
	flags.BoolVar(&opts.LoudLayer, "loud-layer", true, "keep only the loudest recorded layer of a sustained instrument when using -packs")
	flags.StringVar(&opts.FFmpeg, "ffmpeg", "ffmpeg", "ffmpeg binary with libopus for -packs")
	flags.BoolVar(&opts.Profile, "profile", false, "profile the bank after building it (or the -in bank when -out is empty)")
	flags.IntVar(&opts.Block, "block", 128, "profile block frames")
	flags.Float64Var(&opts.Seconds, "seconds", 0.25, "profile duration in seconds")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if opts.Packs != "" {
		if opts.Out == "" {
			return fmt.Errorf("-out is required with -packs")
		}
		return runOpusBank(opts.Packs, opts.Out, opts.Rate, opts.Taps, opts.KBPS, opts.FFmpeg, opusBankOptions{
			loopSeconds: opts.LoopSeconds,
			loudLayer:   opts.LoudLayer,
		})
	}
	// Profile-only mode: -profile with -in pointing at a bank and no -out.
	if opts.Profile && opts.Out == "" {
		if opts.In == "" {
			return fmt.Errorf("-in is required with -profile when -out is empty")
		}
		report, err := RunProfile(opts.In, opts.Rate, opts.Block, opts.Seconds)
		if err != nil {
			return err
		}
		return printReport(output, report)
	}
	if opts.Out == "" {
		return fmt.Errorf("-out is required")
	}
	index, err := BuildBank(opts.Out, opts.In, opts.Rate)
	if err != nil {
		return err
	}
	fmt.Fprintf(output, "bank: %d samples, %d bytes, sample rate %d\n", index.SampleCount, index.TotalBytes, index.SampleRate)
	for _, s := range index.Samples {
		fmt.Fprintf(output, "%016x %s pack=%s kind=%s frames=%d sha256=%s priority=%d\n", s.ID, s.Name, s.Pack, s.Kind, s.Frames, s.SHA256, s.Priority)
	}
	if opts.Profile {
		report, err := RunProfile(opts.Out, opts.Rate, opts.Block, opts.Seconds)
		if err != nil {
			return err
		}
		return printReport(output, report)
	}
	return nil
}

func printReport(output io.Writer, report ProfileReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(output, string(data))
	return nil
}
