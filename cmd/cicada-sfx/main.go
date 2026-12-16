// Command cicada-sfx prints the factory manifest or builds a sound bank from one.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"m31labs.dev/cicada/internal/foley"
)

func main() {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: cicada-sfx [-manifest file.json] [-out new.zip]\nWithout -out, prints the editable JSON recipe.")
		flag.PrintDefaults()
	}
	input := flag.String("manifest", "", "sound bank recipe (default IFF)")
	dest := flag.String("out", "", "write WAV and score archive")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*input, *dest); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(input, dest string) error {
	m := foley.Manifest{Schema: foley.Version, Takes: 4}
	if input == "" {
		for _, f := range foley.Families {
			m.Designs = append(m.Designs, foley.Default(f))
		}
	} else {
		file, err := os.Open(input)
		if err != nil {
			return err
		}
		defer file.Close()
		dec := json.NewDecoder(file)
		dec.DisallowUnknownFields()
		m = foley.Manifest{}
		if err := dec.Decode(&m); err != nil {
			return err
		}
		if dec.Decode(new(any)) != io.EOF {
			return fmt.Errorf("unexpected trailing JSON")
		}
	}
	if dest == "" {
		if err := m.Validate(); err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(m)
	}
	file, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	err = m.Write(context.Background(), file)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		os.Remove(dest)
		if err != nil {
			return err
		}
		return closeErr
	}
	return nil
}
