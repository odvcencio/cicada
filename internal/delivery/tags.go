// Package delivery writes delivery formats for finished renders: FLAC with
// Vorbis comments, Broadcast Wave (bext, iXML and LIST/INFO) and the platform
// loudness presets. It is a leaf package: it imports no other Cicada package,
// reads no clock and writes the same bytes on every architecture.
package delivery

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
)

// Shared metadata keys. Tags (FLAC) and BWFMeta (WAV) both accept these.
const (
	KeyTitle               = "title"
	KeyArtist              = "artist"
	KeyAlbum               = "album"
	KeyDate                = "date"
	KeyISRC                = "isrc"
	KeyTrack               = "track"
	KeyComment             = "comment"
	KeyOriginator          = "originator"
	KeyOriginatorReference = "originator_reference"
	KeyDescription         = "description"
	KeyTimeReference       = "time_reference"
)

// Keys lists the shared metadata keys in a fixed order.
var Keys = []string{
	KeyTitle, KeyArtist, KeyAlbum, KeyDate, KeyISRC, KeyTrack, KeyComment,
	KeyOriginator, KeyOriginatorReference, KeyDescription, KeyTimeReference,
}

// Tags maps a shared key to its value.
type Tags map[string]string

var isrcPattern = regexp.MustCompile(`^[A-Z]{2}[A-Z0-9]{3}[0-9]{7}$`)

// ValidateISRC accepts a 12-character ISRC without hyphens: two letters, three
// letters or digits, seven digits (ISO 3901).
func ValidateISRC(s string) error {
	if !isrcPattern.MatchString(s) {
		return fmt.Errorf("isrc %q: expected 12 characters matching ^[A-Z]{2}[A-Z0-9]{3}[0-9]{7}$ without hyphens", s)
	}
	return nil
}

func validKey(k string) bool {
	for _, key := range Keys {
		if key == k {
			return true
		}
	}
	return false
}

// Validate refuses an unknown key, a bad ISRC and a time_reference that is not
// an unsigned integer. The error names the key.
func (t Tags) Validate() error {
	for _, k := range t.sortedKeys() {
		if !validKey(k) {
			return fmt.Errorf("unknown metadata key %q; expected one of %v", k, Keys)
		}
	}
	if v, ok := t[KeyISRC]; ok {
		if err := ValidateISRC(v); err != nil {
			return err
		}
	}
	if v, ok := t[KeyTimeReference]; ok {
		if _, err := strconv.ParseUint(v, 10, 64); err != nil {
			return fmt.Errorf("time_reference %q: expected a non-negative whole number of samples", v)
		}
	}
	return nil
}

func (t Tags) sortedKeys() []string {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
