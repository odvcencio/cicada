//go:build ignore

// Prepare the same pinned acoustic packs as Studio for a portable score.
// Run with go run ./tools/sampler/prepare_acoustic.go.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"m31labs.dev/cicada/host/recording"
)

func main() {
	out := flag.String("out", "packs", "output pack directory")
	source := flag.String("source", "", "local VSCO 2 CE directory instead of downloading")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "Choose one or more instrument IDs")
		for _, sound := range recording.AcousticSounds() {
			fmt.Fprintf(os.Stderr, "%-24s %s  %.1f MB\n", sound.ID, sound.Name, float64(sound.DownloadBytes)/1e6)
		}
		os.Exit(2)
	}

	client := &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	build := func(id string) (*recording.Pack, error) {
		return recording.BuildAcoustic(context.Background(), client, id)
	}
	if *source != "" {
		root, err := os.OpenRoot(*source)
		if err != nil {
			log.Fatal(err)
		}
		defer root.Close()
		build = func(id string) (*recording.Pack, error) {
			return recording.BuildAcousticFromFS(root.FS(), id)
		}
	}
	for _, id := range flag.Args() {
		pack, err := build(id)
		if err != nil {
			log.Fatalf("%s: %v", id, err)
		}
		dir := filepath.Join(*out, pack.Manifest.ID)
		if err := pack.Write(dir); err != nil {
			log.Fatalf("%s: %v", dir, err)
		}
		fmt.Println(filepath.Join(dir, "manifest.json"), pack.Pin)
	}
}
