//go:build !linux && !darwin

package agent

import (
	"context"
	"os"
	"os/exec"
	"time"
)

func startIPCServer(_ context.Context, _ string, _ func(context.Context) string) func() {
	return func() {}
}

func RequestPreLaunchSync(_ string, _ time.Duration) string {
	return "unsupported_os"
}

func ExecTarget(args []string) error {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
