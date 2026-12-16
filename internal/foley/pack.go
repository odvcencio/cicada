package foley

import (
	"archive/zip"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
)

// Terraces is a call-and-response recording template with two guide tracks.
//
//go:embed terraces.cicada
var Terraces string

const Version = "cicada.sfx.v1"

type Manifest struct {
	Schema  string   `json:"schema"`
	Designs []Design `json:"designs"`
	Takes   int      `json:"takes"`
}

func (m Manifest) Validate() error {
	if m.Schema != Version || m.Takes < 1 || m.Takes > 16 || len(m.Designs) < 1 || len(m.Designs) > len(Families) {
		return fmt.Errorf("expected %s with 1–%d designs and 1–16 takes", Version, len(Families))
	}
	seen := map[string]bool{}
	for _, d := range m.Designs {
		if err := d.Validate(); err != nil {
			return err
		}
		if seen[d.Family] {
			return fmt.Errorf("duplicate sound family %s", d.Family)
		}
		seen[d.Family] = true
	}
	return nil
}

func (m Manifest) Write(ctx context.Context, out io.Writer) error {
	if err := m.Validate(); err != nil {
		return err
	}
	z := zip.NewWriter(out)
	add := func(name string, data []byte) error {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	doc, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err = add("manifest.json", doc); err != nil {
		return err
	}
	for _, d := range m.Designs {
		if d.Family == "crowd" {
			if err := add("vocals/terraces.cicada", []byte(Terraces)); err != nil {
				return err
			}
		}
		for i := 1; i <= m.Takes; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			base := fmt.Sprintf("%s/%s-%02d", d.Family, d.Family, i)
			src, err := d.Source(i)
			if err != nil {
				return err
			}
			wav, err := renderSource(src)
			if err != nil {
				return fmt.Errorf("%s: %w", base, err)
			}
			if err = add(base+".cicada", []byte(src)); err != nil {
				return err
			}
			if err = add(base+".wav", wav); err != nil {
				return err
			}
		}
	}
	return z.Close()
}
