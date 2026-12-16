// Command cicada-vocals renders a vocal session with local WAV takes.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/internal/vocalstudio"
)

func main() {
	out := flag.String("out", "", "new stereo WAV file")
	flag.Usage = func() { fmt.Fprintln(os.Stderr, "Usage: cicada-vocals -out new.wav session.json") }
	flag.Parse()
	if *out == "" || flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path, out string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 1<<20 {
		return fmt.Errorf("session JSON exceeds 1 MiB")
	}
	session, err := vocalstudio.Parse(f)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	load := func(name string) ([]byte, error) {
		file, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > 64<<20 {
			return nil, fmt.Errorf("expected regular WAV up to 64 MiB")
		}
		return io.ReadAll(io.LimitReader(file, 64<<20))
	}
	w, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	err = session.Render(context.Background(), load, w)
	if e := w.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(out)
	}
	return err
}
