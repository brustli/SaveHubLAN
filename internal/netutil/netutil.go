package netutil

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

// LANAddress describes a real physical LAN IPv4 address suitable for mobile/Deck access.
type LANAddress struct {
	Interface string `json:"interface"`
	IP        string `json:"ip"`
	URL       string `json:"url"`
	Priority  int    `json:"-"`
}

var virtualAdapterTokens = []string{
	"wintun", "clash", "mihomo", "meta", "sing-box", "singbox",
	"tailscale", "zerotier", "wireguard", "nordlynx", "proton",
	"vethernet", "hyper-v", "vmware", "vmnet", "virtualbox", "vbox",
	"docker", "wsl", "bluetooth", "teredo", "isatap", "loopback",
	"hamachi", "radmin", "tap-windows", "openvpn", "utun", "tun", "tap",
}

// IsVirtualInterfaceName returns true when an interface name clearly belongs to a VPN,
// TUN adapter, container bridge, or VM hypervisor switch.
func IsVirtualInterfaceName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return true
	}
	// Exact-match short virtual/game-accelerator adapter names (e.g. NetEase UU Booster).
	if lower == "uu" || lower == "leigod" || strings.HasPrefix(lower, "uu ") || strings.HasPrefix(lower, "uu-") || strings.Contains(lower, "uu加速器") {
		return true
	}
	for _, tok := range virtualAdapterTokens {
		if tok == "tun" || tok == "tap" {
			// Match whole word or prefix like "tun0", "tap0", "clash-tun" to avoid false positives.
			if lower == tok || strings.HasPrefix(lower, tok+"0") || strings.HasPrefix(lower, tok+"1") ||
				strings.Contains(lower, " "+tok) || strings.Contains(lower, "-"+tok) || strings.Contains(lower, "_"+tok) {
				return true
			}
			continue
		}
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

// IsFilteredVPNOrLinkLocalIP rejects loopback, link-local APIPA (169.254/16),
// benchmark/Fake-IP TUN ranges (198.18.0.0/15), and non-IPv4 addresses.
func IsFilteredVPNOrLinkLocalIP(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return true
	}
	if ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsLinkLocalMulticast() || ip4.IsMulticast() || ip4.IsUnspecified() {
		return true
	}
	// 198.18.0.0/15 is widely used by Clash/Mihomo/sing-box Fake-IP TUN adapters.
	if ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
		return true
	}
	return false
}

// DetectPhysicalLANAddresses enumerates real physical IPv4 LAN endpoints while excluding
// VPN/TUN/VM virtual interfaces so LAN URLs and QR codes remain reliable under rule-mode proxies.
func DetectPhysicalLANAddresses(port int) []LANAddress {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}

	var results []LANAddress
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if iface.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		if IsVirtualInterfaceName(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if IsFilteredVPNOrLinkLocalIP(ip) {
				continue
			}
			ip4 := ip.To4()
			prio := ipPriority(ip4, iface.Name)
			if prio == 0 {
				continue
			}
			results = append(results, LANAddress{
				Interface: iface.Name,
				IP:        ip4.String(),
				URL:       fmt.Sprintf("http://%s:%d", ip4.String(), port),
				Priority:  prio,
			})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].Priority != results[j].Priority {
			return results[i].Priority > results[j].Priority
		}
		return results[i].IP < results[j].IP
	})
	return results
}

// IsTailscaleIP reports whether ip falls inside Tailscale's CGNAT mesh range (100.64.0.0/10).
func IsTailscaleIP(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
}

// DetectTailscaleAddresses discovers active Tailscale CGNAT IPv4 endpoints (100.64.0.0/10)
// so the Web UI can offer one-click remote fallback URL configuration without polluting LAN discovery.
func DetectTailscaleAddresses(port int) []LANAddress {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var results []LANAddress
	seen := make(map[string]bool)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if !IsTailscaleIP(ip) {
				continue
			}
			ipStr := ip.To4().String()
			if seen[ipStr] {
				continue
			}
			seen[ipStr] = true
			prio := 100
			if strings.Contains(strings.ToLower(iface.Name), "tailscale") {
				prio = 200
			}
			results = append(results, LANAddress{
				Interface: iface.Name,
				IP:        ipStr,
				URL:       fmt.Sprintf("http://%s:%d", ipStr, port),
				Priority:  prio,
			})
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Priority != results[j].Priority {
			return results[i].Priority > results[j].Priority
		}
		return results[i].IP < results[j].IP
	})
	return results
}

func ipPriority(ip4 net.IP, ifaceName string) int {
	if ip4 == nil {
		return 0
	}
	base := 0
	switch {
	case ip4[0] == 192 && ip4[1] == 168:
		base = 300
	case ip4[0] == 10:
		base = 200
	case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31:
		base = 150
	default:
		return 0
	}
	lower := strings.ToLower(ifaceName)
	if strings.Contains(lower, "wi-fi") || strings.Contains(lower, "wifi") || strings.Contains(lower, "wlan") || strings.Contains(lower, "ethernet") || strings.Contains(lower, "以太网") {
		base += 50
	}
	return base
}
