// Command vocoder writes the shared Studio patch catalog for the portable instrument.
package main

import (
	"encoding/json"
	"log"
	"os"

	"m31labs.dev/cicada/internal/vocalstudio/format"
)

func main() {
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"presets": format.VocoderPresets,
		"chords":  format.VocoderChords,
		"waves":   format.VocoderWaves,
		"roots":   format.VocoderRoots(),
	}); err != nil {
		log.Fatal(err)
	}
}
