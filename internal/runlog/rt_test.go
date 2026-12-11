package runlog

import "runtime"

var (
	runtimeOS   = runtime.GOOS
	runtimeArch = runtime.GOARCH
	runtimeCPUs = runtime.NumCPU()
)
