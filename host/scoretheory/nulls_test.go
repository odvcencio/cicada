package scoretheory

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

// optionalNull lists the fields whose documented value is null when the thing
// they describe is absent: a rhythm that is not a named timeline, a chord set
// with no name, a pair of chords that are not both triads. Every other value
// of the document is present; every list is [] when empty.
var optionalNull = map[string]bool{
	"rhythms[].timeline":     true, // null unless the row is a named timeline
	"rhythms[].oddity":       true, // null when the row has an odd number of steps
	"chords[].reading":       true, // null for a set the table does not name
	"harmony[].reading":      true, // the same, for a stretch of harmony
	"progressions[].tonnetz": true, // null unless both chords are major or minor triads
	"key.reading":            true, // null when no pitched note is read
}

// nullPaths walks a decoded document and lists the path of every null in it,
// with array indexes written as [].
func nullPaths(prefix string, value any, out map[string]bool) {
	switch v := value.(type) {
	case nil:
		out[prefix] = true
	case []any:
		for _, item := range v {
			nullPaths(prefix+"[]", item, out)
		}
	case map[string]any:
		for key, item := range v {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			nullPaths(path, item, out)
		}
	}
}

func TestDocumentHasNoUndocumentedNull(t *testing.T) {
	scores := map[string]string{
		"no chords": "cicada 2\ntempo 100\nkey c major\ntrack kit drums {}\ntrack lead acid { octave = 4 }\npattern beat drums { bd: x... x... x... x... }\npattern tune { 1 . 3 . 5 . 3 . }\nscene a { kit = beat lead = tune }\nsong { a*2 }\n",
		"no drums":  "cicada 2\ntempo 100\nkey c major\ntrack keys poly_keys { octave = 3 }\ntrack lead acid { octave = 4 }\npattern pad notes { step = 1/4 gate = 100% [1 3 5] - [4 6 1] - }\npattern tune { 1 . 3 . 5 . 3 . }\nscene a { keys = pad lead = tune }\nsong { a*2 }\n",
		"one track": "cicada 2\ntempo 100\nkey c major\ntrack lead acid { octave = 4 }\npattern tune { 1 . 3 . 5 . 3 . }\nscene a { lead = tune }\nsong { a }\n",
	}
	for name, source := range scores {
		for _, profile := range Profiles {
			r := readText(t, source, Options{Profile: profile})
			data, err := r.MarshalIndented()
			if err != nil {
				t.Fatal(err)
			}
			var doc any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			found := map[string]bool{}
			nullPaths("", doc, found)
			var bad []string
			for path := range found {
				if !optionalNull[path] {
					bad = append(bad, path)
				}
			}
			sort.Strings(bad)
			if len(bad) > 0 {
				t.Errorf("%s (%s): null at %s", name, profile, strings.Join(bad, ", "))
			}
		}
	}
}
