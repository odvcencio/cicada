package styles

import "embed"

// cardFS holds sources.json and every style and technique card. A card lives
// in its own folder beside the files it names: a style's starter score and a
// technique's snippets.
//
//go:embed cards
var cardFS embed.FS
