//go:build windows

package firewall

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Status describes the current Windows Firewall inbound rule status for SaveHub LAN.
type Status struct {
	Supported        bool   `json:"supported"`
	Port             int    `json:"port"`
	LANAllowed       bool   `json:"lan_allowed"`
	TailscaleAllowed bool   `json:"tailscale_allowed"`
	Message          string `json:"message"`
}

var (
	shell32FW        = syscall.NewLazyDLL("shell32.dll")
	procShellExecute = shell32FW.NewProc("ShellExecuteW")
)

func lanRuleName(port int) string {
	return fmt.Sprintf("SaveHub LAN Server (TCP %d)", port)
}

func tailscaleRuleName(port int) string {
	return fmt.Sprintf("SaveHub LAN Server - Tailscale (TCP %d)", port)
}

// CheckStatus queries Windows Defender Firewall without requiring admin elevation.
func CheckStatus(port int) Status {
	lanOK := ruleExists(lanRuleName(port))
	tsOK := ruleExists(tailscaleRuleName(port))

	msg := "尚未放行局域网入站端口（点击一键配置即可）"
	switch {
	case lanOK && tsOK:
		msg = fmt.Sprintf("已放行局域网 + Tailscale 入站 (TCP %d)", port)
	case lanOK:
		msg = fmt.Sprintf("已放行局域网入站 (TCP %d)，Tailscale 未放行", port)
	case tsOK:
		msg = fmt.Sprintf("仅放行 Tailscale 入站 (TCP %d)，局域网未放行", port)
	}

	return Status{
		Supported:        true,
		Port:             port,
		LANAllowed:       lanOK,
		TailscaleAllowed: tsOK,
		Message:          msg,
	}
}

func ruleExists(name string) bool {
	cmd := exec.Command("netsh", "advfirewall", "firewall", "show", "rule", "name="+name)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false
	}
	text := string(out)
	return strings.Contains(text, name)
}

// ApplyRules triggers an elevated Windows UAC PowerShell command to allow inbound TCP port
// on Private LAN (and optionally Tailscale 100.64.0.0/10 on Any profile).
func ApplyRules(port int, includeTailscale bool) (Status, error) {
	if port <= 0 || port > 65535 {
		return Status{}, fmt.Errorf("invalid port %d", port)
	}
	lanName := lanRuleName(port)
	tsName := tailscaleRuleName(port)

	var ps strings.Builder
	ps.WriteString("$ErrorActionPreference='Stop'; ")
	fmt.Fprintf(&ps, "if (Get-NetFirewallRule -DisplayName '%s' -ErrorAction SilentlyContinue) { Remove-NetFirewallRule -DisplayName '%s' }; ", lanName, lanName)
	fmt.Fprintf(&ps, "New-NetFirewallRule -DisplayName '%s' -Direction Inbound -Protocol TCP -LocalPort %d -Action Allow -Profile Private -Description 'Allow Android phone and Steam Deck on LAN to access SaveHub LAN.' | Out-Null; ", lanName, port)
	if includeTailscale {
		fmt.Fprintf(&ps, "if (Get-NetFirewallRule -DisplayName '%s' -ErrorAction SilentlyContinue) { Remove-NetFirewallRule -DisplayName '%s' }; ", tsName, tsName)
		fmt.Fprintf(&ps, "New-NetFirewallRule -DisplayName '%s' -Direction Inbound -Protocol TCP -LocalPort %d -RemoteAddress '100.64.0.0/10' -Action Allow -Profile Any -Description 'Allow encrypted Tailscale peers (100.64.0.0/10) to access SaveHub LAN remotely.' | Out-Null;", tsName, port)
	}

	args := fmt.Sprintf(`-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -Command "%s"`, ps.String())
	if err := shellExecuteRunAs("powershell.exe", args); err != nil {
		return CheckStatus(port), err
	}

	// Poll briefly so the elevated PowerShell command finishes creating the rules before returning.
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		st := CheckStatus(port)
		if st.LANAllowed && (!includeTailscale || st.TailscaleAllowed) {
			return st, nil
		}
		time.Sleep(400 * time.Millisecond)
	}
	return CheckStatus(port), nil
}

func shellExecuteRunAs(file, params string) error {
	verbPtr, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	paramsPtr, err := syscall.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	// ShellExecuteW returns HINSTANCE > 32 on success; <= 32 is an error code (e.g. 5=access denied / user cancelled UAC).
	r, _, _ := procShellExecute.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(paramsPtr)),
		0,
		0, // SW_HIDE
	)
	if r <= 32 {
		return fmt.Errorf("未完成管理员授权（UAC 取消或返回码 %d）", r)
	}
	return nil
}
