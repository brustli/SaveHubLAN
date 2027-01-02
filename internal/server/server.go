package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"savehub/internal/adapter"
	"savehub/internal/config"
	"savehub/internal/firewall"
	"savehub/internal/model"
	"savehub/internal/netutil"
	"savehub/internal/qr"
	"savehub/internal/sse"
	"savehub/internal/vault"
	"savehub/internal/watcher"
	"savehub/internal/ziputil"
)

const ServerVersion = "0.4.1"

// AgentStatus tracks Steam Deck Agent's latest heartbeat report.
type AgentStatus struct {
	Online          bool      `json:"online"`
	DeviceName      string    `json:"device_name,omitempty"`
	Hostname        string    `json:"hostname,omitempty"`
	Version         string    `json:"version,omitempty"`
	ActiveRoute     string    `json:"active_route,omitempty"`
	ActiveURL       string    `json:"active_url,omitempty"`
	EdenRunning     bool      `json:"eden_running"`
	SaveRoot        string    `json:"save_root,omitempty"`
	SyncedGames     int       `json:"synced_games"`
	BinarySHA256    string    `json:"binary_sha256,omitempty"`
	UpdateAvailable bool      `json:"update_available"`
	LastSeenAt      time.Time `json:"last_seen_at,omitempty"`
	AgoSeconds      int64     `json:"ago_seconds"`
}

// HealthResponse is returned by GET /api/health.
type HealthResponse struct {
	Status           string               `json:"status"`
	Version          string               `json:"version"`
	Now              time.Time            `json:"now"`
	Port             int                  `json:"port"`
	AuthEnabled      bool                 `json:"auth_enabled"`
	MDNSEnabled      bool                 `json:"mdns_enabled"`
	MDNSHostname     string               `json:"mdns_hostname,omitempty"`
	VaultDir         string               `json:"vault_dir"`
	PrimaryLANURL    string               `json:"primary_lan_url"`
	PublicLANURL     string               `json:"public_lan_url,omitempty"`
	RemoteURL        string               `json:"remote_url,omitempty"`
	LANAddresses     []netutil.LANAddress `json:"lan_addresses"`
	TailscaleAddrs   []netutil.LANAddress `json:"tailscale_addresses,omitempty"`
	ConfigWritable   bool                 `json:"config_writable"`
	DeckInstallCmd   string               `json:"deck_install_cmd"`
	DeckAgentBuilt   bool                 `json:"deck_agent_built"`
	AgentMeta        AgentBinaryMeta      `json:"agent_meta"`
	TitleDBCount     int                  `json:"titledb_count"`
	GameCount        int                  `json:"game_count"`
	ConflictCount    int                  `json:"conflict_count"`
	SSEClients       int                  `json:"sse_clients"`
	PCWatcher        watcher.Status       `json:"pc_watcher"`
	DeckAgent        AgentStatus          `json:"deck_agent"`
	Devices          []DeviceStatus       `json:"devices"`
}

// Server ties together the Vault, SSE hub, optional PC watcher, REST API, and embedded Web UI.
type Server struct {
	cfg     config.ServerConfig
	cfgPath string
	vault   *vault.Vault
	hub     *sse.Hub
	watcher *watcher.LocalWatcher
	webFS   fs.FS

	mu            sync.RWMutex
	deckHeartbeat AgentStatus
	devices       map[string]DeviceStatus
	activities    []ActivityEvent
	agentBinCache cachedAgentHash
	pairing       *pairingSession
	onConflict    func(game model.GameMeta)
	onStateChange func()

	backupMu      sync.Mutex
	backupRunning bool
	lastBackupAt  time.Time
	lastBackupErr string
	backupWakeCh  chan struct{}
}

// SetConfigPath binds the on-disk config.yaml path so Web UI settings updates persist atomically.
func (s *Server) SetConfigPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfgPath = strings.TrimSpace(path)
}

func (s *Server) snapshotConfig() config.ServerConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// New constructs the SaveHub HTTP server.
func New(cfg config.ServerConfig, v *vault.Vault, hub *sse.Hub, w *watcher.LocalWatcher, webFS fs.FS) *Server {
	s := &Server{
		cfg:          cfg,
		vault:        v,
		hub:          hub,
		watcher:      w,
		webFS:        webFS,
		devices:      make(map[string]DeviceStatus),
		backupWakeCh: make(chan struct{}, 4),
	}
	s.loadActivities()
	s.loadDevices()
	return s
}

// SetTrayHooks registers optional callbacks for Windows System Tray status/notification updates.
func (s *Server) SetTrayHooks(onConflict func(model.GameMeta), onStateChange func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onConflict = onConflict
	s.onStateChange = onStateChange
}

// PrimaryLANURL returns the explicit public_lan_url override (ideal for Docker bridge mode),
// or the best detected physical LAN URL, or localhost fallback.
func (s *Server) PrimaryLANURL() string {
	cfg := s.snapshotConfig()
	if cfg.PublicLANURL != "" {
		return cfg.PublicLANURL
	}
	addrs := netutil.DetectPhysicalLANAddresses(cfg.Port)
	if len(addrs) > 0 {
		return addrs[0].URL
	}
	return fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
}

// DeckStatus returns live online/offline status computed from the last Deck heartbeat.
func (s *Server) DeckStatus() AgentStatus {
	s.mu.RLock()
	st := s.deckHeartbeat
	s.mu.RUnlock()

	if st.LastSeenAt.IsZero() {
		st.Online = false
		st.AgoSeconds = -1
		return st
	}
	age := time.Since(st.LastSeenAt)
	st.AgoSeconds = int64(age.Seconds())
	st.Online = age <= 75*time.Second
	st.UpdateAvailable = isAgentUpdateAvailable(st.Version, st.BinarySHA256, s.AgentMeta())
	return st
}

// ConflictCount counts games currently in conflict state.
func (s *Server) ConflictCount() int {
	games, err := s.vault.ListGames(true, false)
	if err != nil {
		return 0
	}
	n := 0
	for _, g := range games {
		if g.Status == model.StatusConflict || g.ConflictCount > 0 {
			n++
		}
	}
	return n
}

// Handler returns the complete HTTP handler with routing and optional token auth.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public / LAN endpoints (auth middleware checks token when cfg.AuthToken != "").
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/games", s.handleListGames)
	mux.HandleFunc("POST /api/games", s.handleCreateGame)
	mux.HandleFunc("POST /api/upload/auto", s.handleUploadAuto)
	mux.HandleFunc("PATCH /api/games/{platform}/{title_id}", s.handlePatchGame)
	mux.HandleFunc("DELETE /api/games/{platform}/{title_id}", s.handleDeleteGame)
	mux.HandleFunc("GET /api/games/{platform}/{title_id}/download", s.handleDownloadGame)
	mux.HandleFunc("POST /api/games/{platform}/{title_id}/upload", s.handleUploadGame)
	mux.HandleFunc("GET /api/games/{platform}/{title_id}/history", s.handleGetHistory)
	mux.HandleFunc("GET /api/games/{platform}/{title_id}/history/{filename}/download", s.handleDownloadHistory)
	mux.HandleFunc("POST /api/games/{platform}/{title_id}/rollback", s.handleRollback)
	mux.HandleFunc("POST /api/games/{platform}/{title_id}/resolve-conflict", s.handleResolveConflict)
	mux.HandleFunc("GET /api/backup/export-all", s.handleExportAll)
	mux.HandleFunc("GET /api/backup/status", s.handleGetBackupStatus)
	mux.HandleFunc("POST /api/backup/run", s.handleRunBackupNow)
	mux.HandleFunc("GET /api/backup/snapshots/{filename}/download", s.handleDownloadBackupSnapshot)
	mux.HandleFunc("DELETE /api/backup/snapshots/{filename}", s.handleDeleteBackupSnapshot)
	mux.HandleFunc("GET /api/activity", s.handleGetActivity)
	mux.HandleFunc("DELETE /api/activity", s.handleClearActivity)
	mux.HandleFunc("GET /api/titledb/search", s.handleTitleDBSearch)
	mux.HandleFunc("POST /api/titledb/refresh", s.handleTitleDBRefresh)
	mux.HandleFunc("POST /api/agent/heartbeat", s.handleAgentHeartbeat)
	mux.HandleFunc("GET /api/agent/meta", s.handleAgentMeta)
	mux.HandleFunc("POST /api/agent/trigger-update", s.handleTriggerAgentUpdate)
	mux.HandleFunc("GET /api/qr.svg", s.handleQRSVG)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/settings", s.handleUpdateSettings)
	mux.HandleFunc("POST /api/settings/generate-token", s.handleGenerateToken)
	mux.HandleFunc("GET /api/pairing/info", s.handlePairingInfo)
	mux.HandleFunc("POST /api/pairing/create", s.handleCreatePairingCode)
	mux.HandleFunc("DELETE /api/pairing/active", s.handleDeletePairingCode)
	mux.HandleFunc("POST /api/pairing/claim", s.handleClaimPairingCode)
	mux.HandleFunc("GET /api/system/firewall", s.handleGetFirewall)
	mux.HandleFunc("POST /api/system/firewall", s.handleApplyFirewall)
	mux.Handle("GET /api/events", s.hub)

	// Steam Deck LAN one-line installer & zero-CLI graphical toolbox routes.
	mux.HandleFunc("GET /install-deck.sh", s.handleInstallDeckScript)
	mux.HandleFunc("GET /downloads/savehub-agent", s.handleDownloadDeckAgent)
	mux.HandleFunc("GET /downloads/savehub-deck-toolbox.sh", s.handleDownloadDeckToolboxScript)
	mux.HandleFunc("GET /downloads/SaveHub-Deck-Toolbox.desktop", s.handleDownloadDeckDesktopLauncher)

	// Embedded mobile-first PWA Web UI.
	if s.webFS != nil {
		fileServer := http.FileServer(http.FS(s.webFS))
		mux.Handle("/", fileServer)
	}

	return s.authMiddleware(corsMiddleware(mux))
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := s.snapshotConfig()
		if cfg.AuthToken == "" {
			next.ServeHTTP(w, r)
			return
		}
		// Allow static UI assets, manifest, and the 6-digit pairing claim endpoint (which authenticates via short-lived code).
		if (!strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/downloads/savehub-agent") ||
			(r.URL.Path == "/api/pairing/claim" && r.Method == http.MethodPost) {
			next.ServeHTTP(w, r)
			return
		}
		// Allow /api/health to report auth_enabled=true without leaking sensitive details.
		if r.URL.Path == "/api/health" && r.Method == http.MethodGet {
			if !s.hasValidToken(r, cfg.AuthToken) {
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"code":         "AUTH_REQUIRED",
					"error":        "需要访问令牌（auth_token）",
					"auth_enabled": true,
				})
				return
			}
		}
		if !s.hasValidToken(r, cfg.AuthToken) {
			writeAPIError(w, http.StatusUnauthorized, "AUTH_REQUIRED", "未授权：请提供有效的 auth_token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) hasValidToken(r *http.Request, expectedToken string) bool {
	want := []byte(expectedToken)
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		got := []byte(strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")))
		if subtle.ConstantTimeCompare(got, want) == 1 {
			return true
		}
	}
	if q := r.URL.Query().Get("token"); q != "" {
		if subtle.ConstantTimeCompare([]byte(q), want) == 1 {
			return true
		}
	}
	if c, err := r.Cookie("savehub_token"); err == nil {
		rawVal := c.Value
		if unesc, uErr := url.QueryUnescape(rawVal); uErr == nil {
			rawVal = unesc
		}
		if subtle.ConstantTimeCompare([]byte(rawVal), want) == 1 {
			return true
		}
	}
	return false
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	cfg := s.snapshotConfig()
	lanAddrs := netutil.DetectPhysicalLANAddresses(cfg.Port)
	tsAddrs := netutil.DetectTailscaleAddresses(cfg.Port)
	primary := s.PrimaryLANURL()

	games, _ := s.vault.ListGames(true, false)
	conflicts := 0
	for _, g := range games {
		if g.Status == model.StatusConflict || g.ConflictCount > 0 {
			conflicts++
		}
	}

	var pcStatus watcher.Status
	if s.watcher != nil {
		pcStatus = s.watcher.Status()
	} else {
		pcStatus = watcher.Status{Mode: "vault_only", Installed: false, Message: "纯云端存储中心模式"}
	}

	agentMeta := s.AgentMeta()
	installCmd := fmt.Sprintf("curl --noproxy '*' -sSL %s/install-deck.sh | bash", primary)
	if cfg.AuthToken != "" {
		installCmd = fmt.Sprintf(`curl --noproxy '*' -sSL -H "Authorization: Bearer %s" %s/install-deck.sh | bash`, cfg.AuthToken, primary)
	}

	s.mu.RLock()
	cfgWritable := s.cfgPath != ""
	s.mu.RUnlock()

	if dev := strings.TrimSpace(r.Header.Get("X-Device-Name")); dev != "" {
		s.recordClientSeen(dev, r, "health")
	}

	writeJSON(w, http.StatusOK, HealthResponse{
		Status:         "ok",
		Version:        ServerVersion,
		Now:            time.Now().UTC(),
		Port:           cfg.Port,
		AuthEnabled:    cfg.AuthToken != "",
		MDNSEnabled:    cfg.MDNS.Enabled,
		MDNSHostname:   cfg.MDNS.Hostname,
		VaultDir:       s.vault.RootDir(),
		PrimaryLANURL:  primary,
		PublicLANURL:   cfg.PublicLANURL,
		RemoteURL:      cfg.RemoteURL,
		LANAddresses:   lanAddrs,
		TailscaleAddrs: tsAddrs,
		ConfigWritable: cfgWritable,
		DeckInstallCmd: installCmd,
		DeckAgentBuilt: agentMeta.Available,
		AgentMeta:      agentMeta,
		TitleDBCount:   s.vault.TitleDB().Count(),
		GameCount:      len(games),
		ConflictCount:  conflicts,
		SSEClients:     s.hub.ClientCount(),
		PCWatcher:      pcStatus,
		DeckAgent:      s.DeckStatus(),
		Devices:        s.buildDevicesList(),
	})
}

func (s *Server) handleListGames(w http.ResponseWriter, r *http.Request) {
	includeIgnored := r.URL.Query().Get("include_ignored") == "true"
	includeArchived := r.URL.Query().Get("include_archived") == "true"
	games, err := s.vault.ListGames(includeIgnored, includeArchived)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "LIST_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"games": games,
		"total": len(games),
	})
}

func (s *Server) handleUploadAuto(w http.ResponseWriter, r *http.Request) {
	tmpZip, formVals, err := s.receiveMultipartZip(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_UPLOAD", err.Error())
		return
	}
	defer os.Remove(tmpZip)

	opts := model.UploadOptions{
		Platform:     defaultString(formVals["platform"], model.PlatformEden),
		SourceDevice: defaultString(formVals["source_device"], "android"),
		BaseHash:     formVals["base_hash"],
		Force:        formVals["force"] == "true" || formVals["force"] == "1",
		CustomAlias:  formVals["custom_alias"],
	}

	// If the mobile browser supplied per-game localStorage base_hashes map, resolve base_hash
	// once the archive's TitleID is detected during auto-upload.
	if opts.BaseHash == "" && formVals["base_hashes"] != "" {
		var bhMap map[string]string
		if json.Unmarshal([]byte(formVals["base_hashes"]), &bhMap) == nil && len(bhMap) > 0 {
			tmpPeek := tmpZip + ".peek"
			if peek, peekErr := ziputil.SanitizeZipFile(tmpZip, tmpPeek, ziputil.SanitizeOptions{MaxTotalBytes: int64(s.cfg.MaxUploadMB) << 20}); peekErr == nil {
				_ = os.Remove(tmpPeek)
				if peek.DetectedTitleID != "" {
					if h, ok := bhMap[opts.Platform+":"+peek.DetectedTitleID]; ok {
						opts.BaseHash = h
					} else if h, ok := bhMap[peek.DetectedTitleID]; ok {
						opts.BaseHash = h
					}
				}
			} else {
				_ = os.Remove(tmpPeek)
			}
		}
	}

	res, err := s.vault.UploadAuto(tmpZip, opts)
	if err != nil {
		s.writeUploadError(w, err)
		return
	}
	s.handleUploadSideEffects(res, opts.SourceDevice, r)
	status := http.StatusOK
	if res.Outcome == model.OutcomeCreated {
		status = http.StatusCreated
	} else if res.Outcome == model.OutcomeConflict {
		status = http.StatusConflict
	}
	writeJSON(w, status, res)
}

func (s *Server) handleCreateGame(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		tmpZip, formVals, err := s.receiveMultipartZipOptional(r)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "INVALID_UPLOAD", err.Error())
			return
		}
		if tmpZip != "" {
			defer os.Remove(tmpZip)
		}
		platform := defaultString(formVals["platform"], model.PlatformEden)
		titleID := strings.TrimSpace(formVals["title_id"])
		alias := strings.TrimSpace(formVals["custom_alias"])
		device := defaultString(formVals["source_device"], "android")
		res, err := s.vault.CreateGame(platform, titleID, alias, device, tmpZip)
		if err != nil {
			s.writeUploadError(w, err)
			return
		}
		s.handleUploadSideEffects(res, device, r)
		writeJSON(w, http.StatusCreated, res)
		return
	}

	var body struct {
		Platform     string `json:"platform"`
		TitleID      string `json:"title_id"`
		CustomAlias  string `json:"custom_alias"`
		SourceDevice string `json:"source_device"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_JSON", "请求体 JSON 格式错误")
		return
	}
	platform := defaultString(body.Platform, model.PlatformEden)
	device := defaultString(body.SourceDevice, "web-ui")
	res, err := s.vault.CreateGame(platform, body.TitleID, body.CustomAlias, device, "")
	if err != nil {
		s.writeUploadError(w, err)
		return
	}
	s.hub.Broadcast("game_updated", res.Game)
	s.notifyTrayState()
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleUploadGame(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	titleID := r.PathValue("title_id")

	tmpZip, formVals, err := s.receiveMultipartZip(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_UPLOAD", err.Error())
		return
	}
	defer os.Remove(tmpZip)

	opts := model.UploadOptions{
		Platform:     platform,
		TitleID:      titleID,
		SourceDevice: defaultString(formVals["source_device"], "android"),
		BaseHash:     formVals["base_hash"],
		Force:        formVals["force"] == "true" || formVals["force"] == "1",
		CustomAlias:  formVals["custom_alias"],
	}

	res, err := s.vault.UploadFromZip(tmpZip, opts)
	if err != nil {
		s.writeUploadError(w, err)
		return
	}
	s.handleUploadSideEffects(res, opts.SourceDevice, r)
	status := http.StatusOK
	if res.Outcome == model.OutcomeCreated {
		status = http.StatusCreated
	} else if res.Outcome == model.OutcomeConflict {
		status = http.StatusConflict
	}
	writeJSON(w, status, res)
}

func (s *Server) handleDownloadGame(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	titleID := r.PathValue("title_id")
	format := defaultString(r.URL.Query().Get("format"), model.FormatEdenAndroid)
	if format != model.FormatEdenAndroid && format != model.FormatFlat {
		writeAPIError(w, http.StatusBadRequest, "INVALID_FORMAT", "format 仅支持 eden_android 或 flat")
		return
	}

	meta, err := s.vault.GetGame(platform, titleID)
	if err != nil {
		s.writeUploadError(w, err)
		return
	}
	if meta.Revision == 0 {
		writeAPIError(w, http.StatusNotFound, "NO_SAVE", "该游戏尚未上传任何存档")
		return
	}

	filename := vault.SafeDownloadFilename(meta)
	if format == model.FormatFlat {
		filename = strings.TrimSuffix(filename, ".zip") + "_flat.zip"
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
		asciiFallbackFilename(meta, format), url.PathEscape(filename)))
	w.Header().Set("X-Content-Hash", meta.ContentHash)
	w.Header().Set("X-Revision", strconv.Itoa(meta.Revision))
	w.Header().Set("X-Title-Id", meta.TitleID)
	w.Header().Set("X-Download-Format", format)

	if _, err := s.vault.Download(platform, titleID, format, w); err != nil {
		log.Printf("[http] download %s/%s failed: %v", platform, titleID, err)
		return
	}
	dlDev := strings.TrimSpace(r.Header.Get("X-Device-Name"))
	if dlDev == "" {
		dlDev = strings.TrimSpace(r.URL.Query().Get("device"))
	}
	if dlDev == "" {
		ua := strings.ToLower(r.Header.Get("User-Agent"))
		if strings.Contains(ua, "okhttp") || strings.Contains(ua, "android") {
			dlDev = "android"
		} else {
			dlDev = "web-ui"
		}
	}
	s.recordClientSeen(dlDev, r, "download")
	s.recordActivity(ActivityEvent{
		Category: "sync",
		Action:   "download",
		Device:   dlDev,
		Route:    classifyRequestRoute(r, ""),
		Platform: meta.Platform,
		TitleID:  meta.TitleID,
		GameName: meta.EffectiveName(),
		Revision: meta.Revision,
		Bytes:    meta.TotalBytes,
	})
}

func (s *Server) handlePatchGame(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	titleID := r.PathValue("title_id")

	var opts model.PatchGameOptions
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&opts); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_JSON", "请求体 JSON 格式错误")
		return
	}
	meta, err := s.vault.PatchGame(platform, titleID, opts)
	if err != nil {
		s.writeUploadError(w, err)
		return
	}
	s.hub.Broadcast("game_updated", meta)
	s.notifyTrayState()
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleDeleteGame(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("confirm") != "true" {
		writeAPIError(w, http.StatusBadRequest, "CONFIRM_REQUIRED", "彻底删除需要明确携带 ?confirm=true")
		return
	}
	platform := r.PathValue("platform")
	titleID := r.PathValue("title_id")
	gameName := strings.ToUpper(titleID)
	if existing, gErr := s.vault.GetGame(platform, titleID); gErr == nil {
		gameName = existing.EffectiveName()
	}
	if err := s.vault.DeleteGame(platform, titleID); err != nil {
		s.writeUploadError(w, err)
		return
	}
	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "game_deleted",
		Device:   "web-ui",
		Route:    classifyRequestRoute(r, ""),
		Platform: platform,
		TitleID:  strings.ToUpper(titleID),
		GameName: gameName,
	})
	s.hub.Broadcast("game_deleted", map[string]string{
		"platform": platform,
		"title_id": strings.ToUpper(titleID),
	})
	s.notifyTrayState()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleGetHistory(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	titleID := r.PathValue("title_id")
	resp, err := s.vault.GetHistory(platform, titleID)
	if err != nil {
		s.writeUploadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDownloadHistory(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	titleID := r.PathValue("title_id")
	histFile := r.PathValue("filename")
	format := defaultString(r.URL.Query().Get("format"), model.FormatEdenAndroid)
	if format != model.FormatEdenAndroid && format != model.FormatFlat {
		writeAPIError(w, http.StatusBadRequest, "INVALID_FORMAT", "format 仅支持 eden_android 或 flat")
		return
	}

	meta, item, err := s.vault.GetHistoryItem(platform, titleID, histFile)
	if err != nil {
		s.writeUploadError(w, err)
		return
	}

	downloadName := vault.SafeHistoryDownloadFilename(meta, item)
	if format == model.FormatFlat {
		downloadName = strings.TrimSuffix(downloadName, ".zip") + "_flat.zip"
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
		asciiFallbackHistoryFilename(meta, item, format), url.PathEscape(downloadName)))
	if item.ContentHash != "" {
		w.Header().Set("X-Content-Hash", item.ContentHash)
	}
	w.Header().Set("X-Revision", strconv.Itoa(item.Revision))
	w.Header().Set("X-Title-Id", meta.TitleID)
	w.Header().Set("X-Download-Format", format)

	if _, _, err := s.vault.DownloadHistory(platform, titleID, histFile, format, w); err != nil {
		log.Printf("[http] download history %s/%s/%s failed: %v", platform, titleID, histFile, err)
	}
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	titleID := r.PathValue("title_id")
	var body struct {
		Filename     string `json:"filename"`
		SourceDevice string `json:"source_device"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_JSON", "请求体 JSON 格式错误")
		return
	}
	actor := defaultString(body.SourceDevice, "web-ui")
	meta, err := s.vault.Rollback(platform, titleID, body.Filename, actor)
	if err != nil {
		s.writeUploadError(w, err)
		return
	}
	s.recordActivity(ActivityEvent{
		Category: "sync",
		Action:   "rollback",
		Device:   actor,
		Route:    classifyRequestRoute(r, ""),
		Platform: meta.Platform,
		TitleID:  meta.TitleID,
		GameName: meta.EffectiveName(),
		Revision: meta.Revision,
		Bytes:    meta.TotalBytes,
	})
	s.hub.Broadcast("game_updated", meta)
	if s.watcher != nil {
		s.watcher.NotifyRemoteUpdate(meta.Platform, meta.TitleID, actor)
	}
	s.notifyTrayState()
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleResolveConflict(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	titleID := r.PathValue("title_id")
	var body struct {
		ConflictID string `json:"conflict_id"`
		Action     string `json:"action"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_JSON", "请求体 JSON 格式错误")
		return
	}
	meta, err := s.vault.ResolveConflict(platform, titleID, body.ConflictID, body.Action)
	if err != nil {
		s.writeUploadError(w, err)
		return
	}
	s.recordActivity(ActivityEvent{
		Category: "conflict",
		Action:   "conflict_resolved",
		Device:   "web-ui",
		Route:    classifyRequestRoute(r, ""),
		Platform: meta.Platform,
		TitleID:  meta.TitleID,
		GameName: meta.EffectiveName(),
		Revision: meta.Revision,
		Detail:   body.Action,
	})
	s.hub.Broadcast("conflict_resolved", meta)
	s.hub.Broadcast("game_updated", meta)
	if s.watcher != nil {
		s.watcher.NotifyRemoteUpdate(meta.Platform, meta.TitleID, "conflict-resolver")
	}
	s.notifyTrayState()
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleExportAll(w http.ResponseWriter, r *http.Request) {
	filename := fmt.Sprintf("SaveHubLAN_FullBackup_%s.zip", time.Now().Format("20060102_150405"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	if _, err := s.vault.ExportAll(w); err != nil {
		log.Printf("[http] export-all failed: %v", err)
	}
}

func (s *Server) handleTitleDBSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	items := s.vault.TitleDB().Search(q, limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": s.vault.TitleDB().Count(),
	})
}

func (s *Server) handleTitleDBRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	updatedEntries, err := s.vault.TitleDB().RefreshFromURLs(ctx, nil, "", "")
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "TITLEDB_REFRESH_FAILED", "在线更新 TitleDB 失败（可检查网络或代理状态）："+err.Error())
		return
	}
	renamedGames, _ := s.vault.RefreshDisplayNames()
	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "titledb_refreshed",
		Device:   defaultString(s.snapshotConfig().DeviceName, "pc"),
		Route:    classifyRequestRoute(r, ""),
		Detail:   fmt.Sprintf("%d|%d", s.vault.TitleDB().Count(), updatedEntries),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"updated_entries": updatedEntries,
		"renamed_games":   renamedGames,
		"total_entries":   s.vault.TitleDB().Count(),
	})
}

func (s *Server) handleAgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceName   string `json:"device_name"`
		Hostname     string `json:"hostname"`
		Version      string `json:"version"`
		OS           string `json:"os"`
		Arch         string `json:"arch"`
		ActiveURL    string `json:"active_url"`
		BinarySHA256 string `json:"binary_sha256"`
		EdenRunning  bool   `json:"eden_running"`
		SaveRoot     string `json:"save_root"`
		SyncedGames  int    `json:"synced_games"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_JSON", "心跳 JSON 格式错误")
		return
	}
	now := time.Now().UTC()
	devName := defaultString(body.DeviceName, "steam-deck")
	route := classifyRequestRoute(r, body.ActiveURL)
	ip := extractRemoteIP(r)
	agentMeta := s.AgentMeta()
	updAvail := isAgentUpdateAvailable(body.Version, body.BinarySHA256, agentMeta)

	st := AgentStatus{
		Online:          true,
		DeviceName:      devName,
		Hostname:        body.Hostname,
		Version:         body.Version,
		ActiveRoute:     route,
		ActiveURL:       body.ActiveURL,
		EdenRunning:     body.EdenRunning,
		SaveRoot:        body.SaveRoot,
		SyncedGames:     body.SyncedGames,
		BinarySHA256:    body.BinarySHA256,
		UpdateAvailable: updAvail,
		LastSeenAt:      now,
		AgoSeconds:      0,
	}

	devKey := strings.ToLower(devName)
	versionUpgraded := false
	prevVer := ""

	s.mu.Lock()
	if s.devices == nil {
		s.devices = make(map[string]DeviceStatus)
	}
	if prev, ok := s.devices[devKey]; ok && prev.Version != "" && body.Version != "" && prev.Version != body.Version {
		versionUpgraded = true
		prevVer = prev.Version
	}
	s.deckHeartbeat = st
	s.devices[devKey] = DeviceStatus{
		DeviceName:      devName,
		Role:            "agent",
		Hostname:        body.Hostname,
		Version:         body.Version,
		OS:              defaultString(body.OS, "linux"),
		Arch:            defaultString(body.Arch, "amd64"),
		Online:          true,
		ActiveRoute:     route,
		ActiveURL:       body.ActiveURL,
		RemoteIP:        ip,
		EdenRunning:     body.EdenRunning,
		SaveRoot:        body.SaveRoot,
		SyncedGames:     body.SyncedGames,
		BinarySHA256:    body.BinarySHA256,
		UpdateAvailable: updAvail,
		LastSeenAt:      now,
		AgoSeconds:      0,
	}
	s.saveDevicesLocked()
	s.mu.Unlock()

	if versionUpgraded {
		s.recordActivity(ActivityEvent{
			Category: "system",
			Action:   "agent_updated",
			Device:   devName,
			Route:    route,
			Detail:   prevVer + " -> " + body.Version,
		})
	}

	s.hub.Broadcast("agent_heartbeat", st)
	s.notifyTrayState()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"now":              now,
		"server_version":   ServerVersion,
		"update_available": updAvail,
	})
}

func (s *Server) handleQRSVG(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSpace(r.URL.Query().Get("text"))
	if target == "" {
		target = s.PrimaryLANURL()
	}
	svg, err := qr.GenerateSVG(target)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "QR_FAILED", err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(svg))
}

func (s *Server) handleGetFirewall(w http.ResponseWriter, r *http.Request) {
	cfg := s.snapshotConfig()
	writeJSON(w, http.StatusOK, firewall.CheckStatus(cfg.Port))
}

func (s *Server) handleApplyFirewall(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		writeAPIError(w, http.StatusForbidden, "LOCAL_ONLY", "出于安全限制，一键配置 Windows 防火墙仅允许在 PC 本机浏览器 (127.0.0.1) 或系统托盘触发")
		return
	}
	var body struct {
		IncludeTailscale *bool `json:"include_tailscale"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	includeTS := true
	if body.IncludeTailscale != nil {
		includeTS = *body.IncludeTailscale
	}
	cfg := s.snapshotConfig()
	st, err := firewall.ApplyRules(cfg.Port, includeTS)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "FIREWALL_APPLY_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) handleUploadSideEffects(res model.UploadResult, sourceDevice string, r *http.Request) {
	route := classifyRequestRoute(r, "")
	s.recordClientSeen(sourceDevice, r, res.Outcome)

	switch res.Outcome {
	case model.OutcomeCreated, model.OutcomeFastForward:
		act := "upload_updated"
		if res.Outcome == model.OutcomeCreated {
			act = "upload_created"
		}
		s.recordActivity(ActivityEvent{
			Category: "sync",
			Action:   act,
			Device:   sourceDevice,
			Route:    route,
			Platform: res.Game.Platform,
			TitleID:  res.Game.TitleID,
			GameName: res.Game.EffectiveName(),
			Revision: res.Game.Revision,
			Bytes:    res.Game.TotalBytes,
		})
		s.hub.Broadcast("game_updated", res.Game)
		if s.watcher != nil {
			s.watcher.NotifyRemoteUpdate(res.Game.Platform, res.Game.TitleID, sourceDevice)
		}
		s.notifyTrayState()
	case model.OutcomeConflict:
		s.recordActivity(ActivityEvent{
			Category: "conflict",
			Action:   "conflict_detected",
			Device:   sourceDevice,
			Route:    route,
			Platform: res.Game.Platform,
			TitleID:  res.Game.TitleID,
			GameName: res.Game.EffectiveName(),
			Revision: res.Game.Revision,
			Bytes:    res.Game.TotalBytes,
		})
		s.hub.Broadcast("conflict_detected", map[string]any{
			"game":     res.Game,
			"conflict": res.Conflict,
		})
		s.mu.RLock()
		onConf := s.onConflict
		s.mu.RUnlock()
		if onConf != nil {
			onConf(res.Game)
		}
		s.notifyTrayState()
	}
}

func (s *Server) notifyTrayState() {
	s.mu.RLock()
	fn := s.onStateChange
	s.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (s *Server) receiveMultipartZip(r *http.Request) (string, map[string]string, error) {
	tmp, vals, err := s.receiveMultipartZipOptional(r)
	if err != nil {
		return "", nil, err
	}
	if tmp == "" {
		return "", nil, errors.New("缺少上传文件字段 file")
	}
	return tmp, vals, nil
}

func (s *Server) receiveMultipartZipOptional(r *http.Request) (string, map[string]string, error) {
	maxBytes := int64(s.cfg.MaxUploadMB+32) << 20
	r.Body = http.MaxBytesReader(nil, r.Body, maxBytes)

	mr, err := r.MultipartReader()
	if err != nil {
		return "", nil, fmt.Errorf("解析上传表单失败: %w", err)
	}

	vals := make(map[string]string)
	var tmpPath string

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if tmpPath != "" {
				_ = os.Remove(tmpPath)
			}
			return "", nil, fmt.Errorf("读取上传流失败: %w", err)
		}
		name := part.FormName()
		if name == "file" {
			f, err := os.CreateTemp("", "savehub-upload-*.zip")
			if err != nil {
				_ = part.Close()
				return "", nil, err
			}
			tmpPath = f.Name()
			_, copyErr := io.Copy(f, part)
			closeErr := f.Close()
			_ = part.Close()
			if copyErr != nil || closeErr != nil {
				_ = os.Remove(tmpPath)
				return "", nil, fmt.Errorf("保存临时上传文件失败")
			}
		} else {
			b, _ := io.ReadAll(io.LimitReader(part, 16*1024))
			_ = part.Close()
			vals[name] = strings.TrimSpace(string(b))
		}
	}
	return tmpPath, vals, nil
}

func (s *Server) writeUploadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ziputil.ErrTitleIDMismatch):
		writeAPIError(w, http.StatusBadRequest, "TITLE_ID_MISMATCH",
			"跨游戏存档拦截：压缩包内的 TitleID 与当前游戏卡片不一致（"+err.Error()+"）")
	case errors.Is(err, ziputil.ErrMultipleTitlesInZip):
		writeAPIError(w, http.StatusBadRequest, "MULTIPLE_TITLES",
			"压缩包内包含多个游戏的 TitleID 目录，请单独导出单个游戏存档后再上传")
	case errors.Is(err, vault.ErrTitleIDNotDetected):
		writeAPIError(w, http.StatusBadRequest, "TITLE_ID_NOT_DETECTED",
			"未能从压缩包内自动识别 16 位 TitleID（该包为无外壳平铺文件），请使用「手动添加游戏」或在对应游戏卡片上点击上传")
	case errors.Is(err, ziputil.ErrPathTraversal), errors.Is(err, ziputil.ErrSymlinkNotAllowed):
		writeAPIError(w, http.StatusBadRequest, "UNSAFE_ARCHIVE", "压缩包包含非法路径或符号链接，已被安全拦截")
	case errors.Is(err, ziputil.ErrEmptyArchive):
		writeAPIError(w, http.StatusBadRequest, "EMPTY_ARCHIVE", "压缩包内没有有效存档文件，拒绝覆盖云端存档")
	case errors.Is(err, ziputil.ErrTooLarge), errors.Is(err, ziputil.ErrTooManyFiles):
		writeAPIError(w, http.StatusRequestEntityTooLarge, "ARCHIVE_TOO_LARGE", err.Error())
	case errors.Is(err, ziputil.ErrInvalidZip):
		writeAPIError(w, http.StatusBadRequest, "INVALID_ZIP", "不是有效的 ZIP 存档包："+err.Error())
	case errors.Is(err, adapter.ErrInvalidTitleID), errors.Is(err, adapter.ErrInvalidPlatform):
		writeAPIError(w, http.StatusBadRequest, "INVALID_ID", err.Error())
	case errors.Is(err, vault.ErrGameNotFound), errors.Is(err, vault.ErrHistoryNotFound), errors.Is(err, vault.ErrConflictNotFound):
		writeAPIError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, vault.ErrGameAlreadyExists):
		writeAPIError(w, http.StatusConflict, "ALREADY_EXISTS", "该游戏已在云端存档库中存在")
	case errors.Is(err, vault.ErrInvalidAction):
		writeAPIError(w, http.StatusBadRequest, "INVALID_ACTION", err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
	}
}

func asciiFallbackFilename(meta model.GameMeta, format string) string {
	suffix := ""
	if format == model.FormatFlat {
		suffix = "_flat"
	}
	return fmt.Sprintf("%s_rev%d%s.zip", meta.TitleID, meta.Revision, suffix)
}

func asciiFallbackHistoryFilename(meta model.GameMeta, item model.HistoryItem, format string) string {
	suffix := ""
	if format == model.FormatFlat {
		suffix = "_flat"
	}
	return fmt.Sprintf("%s_history_rev%d%s.zip", meta.TitleID, item.Revision, suffix)
}

func defaultString(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return strings.TrimSpace(val)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAPIError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"code":  code,
		"error": msg,
	})
}
