package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const devicesFileName = "devices.json"

// DeviceStatus describes any connected or recently active device in the SaveHub network.
type DeviceStatus struct {
	DeviceName      string    `json:"device_name"`
	Role            string    `json:"role"` // "server" | "agent" | "client"
	Hostname        string    `json:"hostname,omitempty"`
	Version         string    `json:"version,omitempty"`
	OS              string    `json:"os,omitempty"`
	Arch            string    `json:"arch,omitempty"`
	Online          bool      `json:"online"`
	ActiveRoute     string    `json:"active_route,omitempty"` // "local" | "lan" | "tailscale" | "remote"
	ActiveURL       string    `json:"active_url,omitempty"`
	RemoteIP        string    `json:"remote_ip,omitempty"`
	EdenRunning     bool      `json:"eden_running"`
	SaveRoot        string    `json:"save_root,omitempty"`
	SyncedGames     int       `json:"synced_games"`
	BinarySHA256    string    `json:"binary_sha256,omitempty"`
	UpdateAvailable bool      `json:"update_available"`
	LastAction      string    `json:"last_action,omitempty"`
	LastSeenAt      time.Time `json:"last_seen_at,omitempty"`
	AgoSeconds      int64     `json:"ago_seconds"`
}

// AgentBinaryMeta describes the Linux steam-deck agent binary hosted by this server.
type AgentBinaryMeta struct {
	Available     bool      `json:"available"`
	ServerVersion string    `json:"server_version"`
	Arch          string    `json:"arch"`
	Size          int64     `json:"size,omitempty"`
	SHA256        string    `json:"sha256,omitempty"`
	ModTime       time.Time `json:"mod_time,omitempty"`
}

type cachedAgentHash struct {
	path    string
	size    int64
	modTime time.Time
	sha256  string
}

func (s *Server) devicesFilePath() string {
	if s.vault == nil {
		return ""
	}
	return filepath.Join(s.vault.RootDir(), devicesFileName)
}

func (s *Server) loadDevices() {
	path := s.devicesFilePath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var m map[string]DeviceStatus
	if err := json.Unmarshal(raw, &m); err == nil && len(m) > 0 {
		s.mu.Lock()
		if s.devices == nil {
			s.devices = make(map[string]DeviceStatus)
		}
		for k, v := range m {
			v.Online = false
			s.devices[k] = v
		}
		s.mu.Unlock()
	}
}

func (s *Server) saveDevicesLocked() {
	path := s.devicesFilePath()
	if path == "" {
		return
	}
	raw, err := json.MarshalIndent(s.devices, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err == nil {
		if renameErr := os.Rename(tmp, path); renameErr != nil {
			_ = os.Remove(tmp)
			_ = os.WriteFile(path, raw, 0o644)
		}
	}
}

// AgentMeta returns cached metadata (including SHA-256) for data/agent-bin/savehub-agent.
func (s *Server) AgentMeta() AgentBinaryMeta {
	cfg := s.snapshotConfig()
	binPath := filepath.Join(cfg.AgentBinDir, "savehub-agent")
	meta := AgentBinaryMeta{
		Available:     false,
		ServerVersion: ServerVersion,
		Arch:          "linux/amd64",
	}
	st, err := os.Stat(binPath)
	if err != nil || st.IsDir() {
		return meta
	}
	meta.Available = true
	meta.Size = st.Size()
	meta.ModTime = st.ModTime().UTC()

	s.mu.RLock()
	cached := s.agentBinCache
	s.mu.RUnlock()

	if cached.path == binPath && cached.size == st.Size() && cached.modTime.Equal(st.ModTime()) && cached.sha256 != "" {
		meta.SHA256 = cached.sha256
		return meta
	}

	f, err := os.Open(binPath)
	if err != nil {
		return meta
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return meta
	}
	sum := hex.EncodeToString(h.Sum(nil))
	meta.SHA256 = sum

	s.mu.Lock()
	s.agentBinCache = cachedAgentHash{
		path:    binPath,
		size:    st.Size(),
		modTime: st.ModTime(),
		sha256:  sum,
	}
	s.mu.Unlock()
	return meta
}

func (s *Server) handleAgentMeta(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.AgentMeta())
}

func (s *Server) handleTriggerAgentUpdate(w http.ResponseWriter, r *http.Request) {
	meta := s.AgentMeta()
	if !meta.Available || meta.SHA256 == "" {
		writeAPIError(w, http.StatusNotFound, "AGENT_BINARY_MISSING",
			"服务端未检测到 Linux 版 savehub-agent 二进制文件（data/agent-bin/savehub-agent），无法远程推送升级")
		return
	}
	now := time.Now().UTC()
	payload := map[string]any{
		"server_version": meta.ServerVersion,
		"sha256":         meta.SHA256,
		"size":           meta.Size,
		"requested_at":   now,
	}
	if s.hub != nil {
		s.hub.Broadcast("agent_update_requested", payload)
	}
	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "agent_update_triggered",
		Device:   s.snapshotConfig().DeviceName,
		Route:    classifyRequestRoute(r, ""),
		Detail:   meta.ServerVersion,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"server_version": meta.ServerVersion,
		"sha256":         meta.SHA256,
		"sse_clients":    s.hub.ClientCount(),
	})
}

func (s *Server) recordClientSeen(deviceName string, r *http.Request, action string) {
	name := strings.TrimSpace(deviceName)
	if name == "" {
		return
	}
	// Do not overwrite server or dedicated agent entries with generic client metadata.
	lower := strings.ToLower(name)
	if lower == "web-ui" || lower == "conflict-resolver" {
		return
	}
	cfg := s.snapshotConfig()
	if strings.EqualFold(name, cfg.DeviceName) {
		return
	}

	now := time.Now().UTC()
	route := classifyRequestRoute(r, "")
	ip := extractRemoteIP(r)

	s.mu.Lock()
	if s.devices == nil {
		s.devices = make(map[string]DeviceStatus)
	}
	existing, exists := s.devices[lower]
	if exists && existing.Role == "agent" {
		// Preserve agent role & telemetry; just update last action/seen.
		existing.LastAction = action
		existing.LastSeenAt = now
		if route != "" {
			existing.ActiveRoute = route
		}
		if ip != "" {
			existing.RemoteIP = ip
		}
		s.devices[lower] = existing
		s.saveDevicesLocked()
		s.mu.Unlock()
		return
	}

	dev := existing
	dev.DeviceName = name
	dev.Role = "client"
	if dev.OS == "" {
		dev.OS = inferClientOS(name, r)
	}
	dev.ActiveRoute = route
	dev.RemoteIP = ip
	dev.LastAction = action
	dev.LastSeenAt = now
	dev.Online = true
	dev.AgoSeconds = 0
	s.devices[lower] = dev
	s.saveDevicesLocked()
	s.mu.Unlock()
}

func (s *Server) buildDevicesList() []DeviceStatus {
	cfg := s.snapshotConfig()
	agentMeta := s.AgentMeta()
	now := time.Now().UTC()

	hn, _ := os.Hostname()
	pcRunning := false
	if s.watcher != nil {
		pcRunning = s.watcher.Status().EdenRunning
	}
	serverDev := DeviceStatus{
		DeviceName:  defaultString(cfg.DeviceName, "pc"),
		Role:        "server",
		Hostname:    hn,
		Version:     ServerVersion,
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		Online:      true,
		ActiveRoute: "local",
		ActiveURL:   s.PrimaryLANURL(),
		EdenRunning: pcRunning,
		LastSeenAt:  now,
		AgoSeconds:  0,
	}

	out := []DeviceStatus{serverDev}

	s.mu.RLock()
	others := make([]DeviceStatus, 0, len(s.devices))
	for _, d := range s.devices {
		if strings.EqualFold(d.DeviceName, serverDev.DeviceName) && d.Role == "server" {
			continue
		}
		if !d.LastSeenAt.IsZero() {
			age := now.Sub(d.LastSeenAt)
			if age < 0 {
				age = 0
			}
			d.AgoSeconds = int64(age.Seconds())
			if d.Role == "agent" {
				d.Online = age <= 75*time.Second
			} else {
				d.Online = age <= 5*time.Minute
			}
		} else {
			d.Online = false
			d.AgoSeconds = -1
		}
		if d.Role == "agent" {
			d.UpdateAvailable = isAgentUpdateAvailable(d.Version, d.BinarySHA256, agentMeta)
		}
		others = append(others, d)
	}
	s.mu.RUnlock()

	sort.Slice(others, func(i, j int) bool {
		if others[i].Role != others[j].Role {
			if others[i].Role == "agent" {
				return true
			}
			if others[j].Role == "agent" {
				return false
			}
		}
		if others[i].Online != others[j].Online {
			return others[i].Online
		}
		return others[i].LastSeenAt.After(others[j].LastSeenAt)
	})
	return append(out, others...)
}

func isAgentUpdateAvailable(agentVersion, agentSHA string, meta AgentBinaryMeta) bool {
	if !meta.Available || meta.SHA256 == "" {
		return false
	}
	if agentSHA != "" {
		return !strings.EqualFold(strings.TrimSpace(agentSHA), meta.SHA256)
	}
	if agentVersion != "" && agentVersion != meta.ServerVersion {
		return true
	}
	// Legacy agents (< 0.4.1) didn't report version or sha256 in heartbeat; offer upgrade when available.
	return agentVersion == "" && agentSHA == ""
}

func extractRemoteIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	return strings.Trim(host, "[]")
}

func classifyRequestRoute(r *http.Request, activeURL string) string {
	// Prefer inspecting activeURL host if provided by client/agent.
	if activeURL != "" {
		if u, err := url.Parse(activeURL); err == nil {
			if ip := net.ParseIP(u.Hostname()); ip != nil {
				return classifyIP(ip)
			}
		}
	}
	ipStr := extractRemoteIP(r)
	if ip := net.ParseIP(ipStr); ip != nil {
		return classifyIP(ip)
	}
	return "lan"
}

func classifyIP(ip net.IP) string {
	if ip == nil {
		return "lan"
	}
	if ip.IsLoopback() {
		return "local"
	}
	if ip4 := ip.To4(); ip4 != nil {
		// Tailscale CGNAT range: 100.64.0.0/10
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return "tailscale"
		}
		if ip4[0] == 10 ||
			(ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31) ||
			(ip4[0] == 192 && ip4[1] == 168) {
			return "lan"
		}
		return "remote"
	}
	// Tailscale IPv6 ULA prefix fd7a:115c:a1e0::/48
	if strings.HasPrefix(strings.ToLower(ip.String()), "fd7a:115c:a1e0:") {
		return "tailscale"
	}
	if ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return "lan"
	}
	return "remote"
}

func inferClientOS(deviceName string, r *http.Request) string {
	d := strings.ToLower(deviceName)
	ua := ""
	if r != nil {
		ua = strings.ToLower(r.Header.Get("User-Agent"))
	}
	if strings.Contains(d, "android") || strings.Contains(d, "phone") || strings.Contains(ua, "android") || strings.Contains(ua, "okhttp") {
		return "android"
	}
	if strings.Contains(d, "deck") || strings.Contains(d, "steamos") || strings.Contains(ua, "linux") {
		return "linux"
	}
	if strings.Contains(d, "win") || strings.Contains(ua, "windows") {
		return "windows"
	}
	return ""
}
