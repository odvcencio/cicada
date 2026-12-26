package audioasset

import (
	"encoding/binary"
	"os"
	"runtime"

	"golang.org/x/sys/windows"
)

func previewChange(f *os.File, _ os.FileInfo) int64 {
	// FILE_BASIC_INFO starts with four 64-bit times. The fourth is
	// ChangeTime, which is distinct from the file's LastWriteTime.
	var basic [40]byte
	err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileBasicInfo, &basic[0], uint32(len(basic)))
	runtime.KeepAlive(f)
	if err != nil {
		return 0
	}
	return int64(binary.LittleEndian.Uint64(basic[24:]))
}
