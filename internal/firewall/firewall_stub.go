//go:build !windows

package firewall

import "errors"

// Status describes firewall rule status (non-Windows builds report unsupported cleanly).
type Status struct {
	Supported        bool   `json:"supported"`
	Port             int    `json:"port"`
	LANAllowed       bool   `json:"lan_allowed"`
	TailscaleAllowed bool   `json:"tailscale_allowed"`
	Message          string `json:"message"`
}

func CheckStatus(port int) Status {
	return Status{
		Supported: false,
		Port:      port,
		Message:   "非 Windows 宿主机（Docker/Linux 请直接放行映射端口）",
	}
}

func ApplyRules(port int, includeTailscale bool) (Status, error) {
	return CheckStatus(port), errors.New("仅 Windows 服务端支持一键配置 Windows 防火墙")
}
