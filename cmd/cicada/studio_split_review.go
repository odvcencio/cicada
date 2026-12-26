package main

import (
	"crypto/sha256"
	"encoding/json"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

// Studio keeps one large linked-split diff with the snapshot that produced
// it. The agent process keeps no source text between calls. A generation
// change (including Undo) invalidates the receipt even on identical bytes.
type studioSplitReview struct {
	request          [32]byte
	generation, diff string
	notation         *project.NotationSnapshot
}

// Call with s.mu held after the usual project, revision and capture checks.
// Linked audio splits change only the arrangement and never do a render
// comparison. A pattern split or a mixed batch must take the ordinary path.
func (s *studio) splitReview(current []byte, revision string, env edits.Envelope) *studioSplitReview {
	c := s.compileCache
	if c == nil || c.parseErr != nil || revision == "" || revision != c.sourceRevision || len(env.Intents) == 0 {
		return nil
	}
	for _, intent := range env.Intents {
		if split, ok := intent.(*edits.SplitClip); !ok || !split.Linked {
			return nil
		}
	}
	if !c.matches(s, current, false) {
		return nil
	}
	generation := readGenerationBestEffort(s.path)
	if generation == "" {
		return nil
	}
	body, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	key := sha256.Sum256(body)
	if r := c.splitReview; r != nil && r.request == key && r.generation == generation {
		return r
	}
	return &studioSplitReview{request: key, generation: generation}
}

func studioReviewResponse(current []byte, revision, generation, diff string, opts edits.Options) map[string]any {
	return map[string]any{
		"diff": diff, "revision": studioRevision(current), "source_revision": revision,
		"generation": generation, "file_revisions": fileRevisions(opts), "valid": true, "dryRun": true,
	}
}
