//go:build windows

package eden

import (
	"strings"
	"syscall"
	"unsafe"
)

func isEdenProcessRunning() (bool, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, err
	}
	defer syscall.CloseHandle(snap)

	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))

	err = syscall.Process32First(snap, &entry)
	for err == nil {
		exe := strings.ToLower(syscall.UTF16ToString(entry.ExeFile[:]))
		if exe == "eden.exe" || exe == "eden-qt.exe" || strings.HasPrefix(exe, "eden-") && strings.HasSuffix(exe, ".exe") {
			return true, nil
		}
		err = syscall.Process32Next(snap, &entry)
	}
	return false, nil
}
