//go:build linux

package eden

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func isEdenProcessRunning() (bool, error) {
	myPID := os.Getpid()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == myPID {
			continue
		}
		if procMatchesEden(filepath.Join("/proc", e.Name())) {
			return true, nil
		}
	}
	return false, nil
}

func procMatchesEden(procDir string) bool {
	if commRaw, err := os.ReadFile(filepath.Join(procDir, "comm")); err == nil {
		comm := strings.ToLower(strings.TrimSpace(string(commRaw)))
		if comm == "eden" || comm == "eden-qt" || comm == "eden.appimage" {
			return true
		}
	}
	if cmdRaw, err := os.ReadFile(filepath.Join(procDir, "cmdline")); err == nil && len(cmdRaw) > 0 {
		parts := bytes.Split(cmdRaw, []byte{0})
		for _, p := range parts {
			arg := strings.ToLower(string(p))
			if arg == "" {
				continue
			}
			// Never self-match savehub-agent or helper wrapper commands.
			if strings.Contains(arg, "savehub-agent") || strings.Contains(arg, "savehub-server") {
				return false
			}
		}
		// Inspect argv[0] (and AppImage binary arg if invoked via wrapper/fuse).
		for i := 0; i < len(parts) && i < 2; i++ {
			base := strings.ToLower(filepath.Base(string(parts[i])))
			if base == "eden" || base == "eden-qt" || strings.HasPrefix(base, "eden") && strings.HasSuffix(base, ".appimage") {
				return true
			}
		}
	}
	return false
}
