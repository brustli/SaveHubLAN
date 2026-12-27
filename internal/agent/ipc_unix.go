//go:build linux || darwin

package agent

import (
	"bufio"
	"context"
	"log"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

func startIPCServer(ctx context.Context, sockPath string, onSync func(context.Context) string) func() {
	if sockPath == "" {
		return func() {}
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		log.Printf("[agent] IPC socket %s unavailable: %v", sockPath, err)
		return func() {}
	}
	_ = os.Chmod(sockPath, 0o600)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(8 * time.Second))
				line, _ := bufio.NewReader(c).ReadString('\n')
				if strings.TrimSpace(line) == "SYNC_NOW" {
					reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
					res := onSync(reqCtx)
					cancel()
					_, _ = c.Write([]byte(res + "\n"))
				}
			}(conn)
		}
	}()

	return func() {
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}
}

// RequestPreLaunchSync signals the running background daemon over UNIX socket and waits
// up to timeout for any pending pull to finish. Fails open in <200ms if daemon or PC is offline.
func RequestPreLaunchSync(sockPath string, timeout time.Duration) string {
	if sockPath == "" {
		sockPath = "/tmp/savehub-agent.sock"
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	conn, err := net.DialTimeout("unix", sockPath, 200*time.Millisecond)
	if err != nil {
		return "daemon_unavailable"
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write([]byte("SYNC_NOW\n")); err != nil {
		return "ipc_error"
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return "timeout"
	}
	return strings.TrimSpace(line)
}

// ExecTarget replaces the current process with the target Eden command via syscall.Exec,
// ensuring Steam Deck Gaming Mode tracks the Eden PID natively with zero wrapper overhead.
func ExecTarget(args []string) error {
	binPath, err := exec.LookPath(args[0])
	if err != nil {
		binPath = args[0]
	}
	return syscall.Exec(binPath, args, os.Environ())
}
