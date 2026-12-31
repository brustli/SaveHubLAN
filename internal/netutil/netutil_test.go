package netutil

import (
	"net"
	"testing"
)

func TestVPNAndVirtualInterfaceFiltering(t *testing.T) {
	virtuals := []string{
		"Clash", "Meta", "Mihomo TUN", "Wintun Userspace Tunnel",
		"sing-box tun", "vEthernet (WSL)", "VMware Network Adapter VMnet8",
		"Tailscale", "ZeroTier One", "tun0", "Bluetooth Network Connection",
		"UU", "UU加速器",
	}
	for _, name := range virtuals {
		if !IsVirtualInterfaceName(name) {
			t.Errorf("expected %q to be filtered as virtual interface", name)
		}
	}

	physicals := []string{
		"WLAN", "Wi-Fi", "以太网", "Ethernet", "en0", "eth0", "enp3s0",
	}
	for _, name := range physicals {
		if IsVirtualInterfaceName(name) {
			t.Errorf("expected physical interface %q NOT to be filtered", name)
		}
	}

	if !IsFilteredVPNOrLinkLocalIP(net.ParseIP("198.18.0.1")) {
		t.Errorf("expected Clash Fake-IP 198.18.0.1 to be filtered")
	}
	if !IsFilteredVPNOrLinkLocalIP(net.ParseIP("169.254.12.34")) {
		t.Errorf("expected APIPA 169.254.12.34 to be filtered")
	}
	if IsFilteredVPNOrLinkLocalIP(net.ParseIP("192.168.31.88")) {
		t.Errorf("expected real LAN IP 192.168.31.88 NOT to be filtered")
	}

	if !IsTailscaleIP(net.ParseIP("100.78.105.103")) {
		t.Errorf("expected 100.78.105.103 to be recognized as Tailscale CGNAT IP")
	}
	if IsTailscaleIP(net.ParseIP("100.128.0.1")) || IsTailscaleIP(net.ParseIP("192.168.0.101")) {
		t.Errorf("expected non-CGNAT IPs not to match Tailscale range")
	}
}
