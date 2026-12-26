//go:build !windows && !linux && !darwin

package audioasset

import "os"

// Without a change stamp fall back to a complete pin check on every open.
func previewChange(*os.File, os.FileInfo) int64 { return 0 }
