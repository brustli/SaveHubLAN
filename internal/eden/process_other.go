//go:build !windows && !linux

package eden

func isEdenProcessRunning() (bool, error) {
	return false, nil
}
