package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"savehub/internal/config"
	"savehub/internal/netutil"
)

const (
	pairingCodeTTL      = 5 * time.Minute
	pairingMaxClaims    = 5
	pairingMaxFailures  = 5
	tokenAlphabet       = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

type pairingSession struct {
	Code        string
	ExpiresAt   time.Time
	MaxClaims   int
	ClaimCount  int
	FailedTries int
}

type activePairingView struct {
	Code            string    `json:"code"`
	FormattedCode   string    `json:"formatted_code"`
	ExpiresAt       time.Time `json:"expires_at"`
	ExpiresInSec    int64     `json:"expires_in_sec"`
	RemainingClaims int       `json:"remaining_claims"`
}

type pairingPayload struct {
	V      int    `json:"v"`
	LAN    string `json:"lan"`
	Remote string `json:"remote,omitempty"`
	Token  string `json:"token,omitempty"`
	Name   string `json:"name,omitempty"`
}

type settingsResponse struct {
	PublicLANURL   string               `json:"public_lan_url"`
	RemoteURL      string               `json:"remote_url"`
	AuthToken      string               `json:"auth_token"`
	AuthEnabled    bool                 `json:"auth_enabled"`
	DeviceName     string               `json:"device_name"`
	MaxHistory     int                  `json:"max_history"`
	MDNSEnabled    bool                 `json:"mdns_enabled"`
	MDNSHostname   string               `json:"mdns_hostname"`
	ConfigPath     string               `json:"config_path,omitempty"`
	ConfigWritable bool                 `json:"config_writable"`
	EnvLocked      []string             `json:"env_locked,omitempty"`
	PrimaryLANURL       string               `json:"primary_lan_url"`
	LANAddresses        []netutil.LANAddress `json:"lan_addresses"`
	TailscaleAddrs      []netutil.LANAddress `json:"tailscale_addresses"`
	BackupEnabled       bool                 `json:"backup_enabled"`
	BackupDir           string               `json:"backup_dir"`
	BackupIntervalHours int                  `json:"backup_interval_hours"`
	BackupKeepCount     int                  `json:"backup_keep_count"`
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.buildSettingsResponse())
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PublicLANURL        *string `json:"public_lan_url"`
		RemoteURL           *string `json:"remote_url"`
		AuthToken           *string `json:"auth_token"`
		DeviceName          *string `json:"device_name"`
		MaxHistory          *int    `json:"max_history"`
		BackupEnabled       *bool   `json:"backup_enabled"`
		BackupDir           *string `json:"backup_dir"`
		BackupIntervalHours *int    `json:"backup_interval_hours"`
		BackupKeepCount     *int    `json:"backup_keep_count"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_JSON", "请求体 JSON 格式错误")
		return
	}

	s.mu.Lock()
	next := s.cfg
	oldToken := s.cfg.AuthToken

	if req.PublicLANURL != nil {
		u, err := validateOptionalHTTPURL(*req.PublicLANURL)
		if err != nil {
			s.mu.Unlock()
			writeAPIError(w, http.StatusBadRequest, "INVALID_LAN_URL", "局域网主地址格式无效："+err.Error())
			return
		}
		next.PublicLANURL = u
	}
	if req.RemoteURL != nil {
		u, err := validateOptionalHTTPURL(*req.RemoteURL)
		if err != nil {
			s.mu.Unlock()
			writeAPIError(w, http.StatusBadRequest, "INVALID_REMOTE_URL", "外网备用地址格式无效："+err.Error())
			return
		}
		next.RemoteURL = u
	}
	if req.AuthToken != nil {
		tok := strings.TrimSpace(*req.AuthToken)
		if tok != "" && len(tok) < 6 {
			s.mu.Unlock()
			writeAPIError(w, http.StatusBadRequest, "TOKEN_TOO_SHORT", "访问令牌至少需要 6 个字符（或留空表示局域网免密）")
			return
		}
		next.AuthToken = tok
	}
	if req.DeviceName != nil {
		name := strings.TrimSpace(*req.DeviceName)
		if name != "" {
			next.DeviceName = name
		}
	}
	if req.MaxHistory != nil {
		if *req.MaxHistory < 1 || *req.MaxHistory > 100 {
			s.mu.Unlock()
			writeAPIError(w, http.StatusBadRequest, "INVALID_MAX_HISTORY", "历史快照保留份数需在 1～100 之间")
			return
		}
		next.MaxHistory = *req.MaxHistory
	}
	backupChanged := false
	if req.BackupEnabled != nil {
		if next.Backup.Enabled != *req.BackupEnabled {
			backupChanged = true
		}
		next.Backup.Enabled = *req.BackupEnabled
	}
	if req.BackupDir != nil {
		d := strings.TrimSpace(*req.BackupDir)
		if d != "" {
			if next.Backup.Dir != d {
				backupChanged = true
			}
			next.Backup.Dir = d
		}
	}
	if req.BackupIntervalHours != nil {
		if *req.BackupIntervalHours < 1 || *req.BackupIntervalHours > 720 {
			s.mu.Unlock()
			writeAPIError(w, http.StatusBadRequest, "INVALID_BACKUP_INTERVAL", "定时备份间隔需在 1～720 小时之间")
			return
		}
		if next.Backup.IntervalHours != *req.BackupIntervalHours {
			backupChanged = true
		}
		next.Backup.IntervalHours = *req.BackupIntervalHours
	}
	if req.BackupKeepCount != nil {
		if *req.BackupKeepCount < 1 || *req.BackupKeepCount > 90 {
			s.mu.Unlock()
			writeAPIError(w, http.StatusBadRequest, "INVALID_BACKUP_KEEP", "备份保留份数需在 1～90 之间")
			return
		}
		next.Backup.KeepCount = *req.BackupKeepCount
	}

	cfgPath := s.cfgPath
	if cfgPath != "" {
		if err := config.SaveServerConfigYAML(cfgPath, next); err != nil {
			s.mu.Unlock()
			writeAPIError(w, http.StatusInternalServerError, "SAVE_CONFIG_FAILED", "保存配置文件失败："+err.Error())
			return
		}
	}
	s.cfg = next
	tokenChanged := oldToken != next.AuthToken
	s.mu.Unlock()

	// Keep the current browser session seamlessly authenticated when auth_token changes.
	if tokenChanged {
		if next.AuthToken != "" {
			http.SetCookie(w, &http.Cookie{
				Name:     "savehub_token",
				Value:    url.QueryEscape(next.AuthToken),
				Path:     "/",
				SameSite: http.SameSiteLaxMode,
			})
		} else {
			http.SetCookie(w, &http.Cookie{
				Name:   "savehub_token",
				Value:  "",
				Path:   "/",
				MaxAge: -1,
			})
		}
	}

	if backupChanged {
		s.notifyBackupConfigChanged()
	}
	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "settings_updated",
		Device:   defaultString(next.DeviceName, "pc"),
		Route:    classifyRequestRoute(r, ""),
	})
	s.notifyTrayState()
	resp := s.buildSettingsResponse()
	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "pairing_claimed",
		Device:   extractRemoteIP(r),
		Route:    classifyRequestRoute(r, ""),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"settings":      resp,
		"token_changed": tokenChanged,
		"persisted":     cfgPath != "",
	})
}

func (s *Server) handleGenerateToken(w http.ResponseWriter, r *http.Request) {
	tok, err := generateStrongToken()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "TOKEN_GEN_FAILED", err.Error())
		return
	}
	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "pairing_claimed",
		Device:   extractRemoteIP(r),
		Route:    classifyRequestRoute(r, ""),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"token": tok,
	})
}

func (s *Server) handlePairingInfo(w http.ResponseWriter, r *http.Request) {
	cfg := s.snapshotConfig()
	lanURL := strings.TrimRight(strings.TrimSpace(r.URL.Query().Get("lan")), "/")
	if lanURL == "" {
		lanURL = s.PrimaryLANURL()
	}
	remoteURL := strings.TrimRight(strings.TrimSpace(cfg.RemoteURL), "/")

	pairURI := buildPairingURI(lanURL, remoteURL, cfg.AuthToken, cfg.DeviceName)
	pairText := encodePairingCodeText(pairingPayload{
		V:      1,
		LAN:    lanURL,
		Remote: remoteURL,
		Token:  cfg.AuthToken,
		Name:   cfg.DeviceName,
	})

	s.mu.Lock()
	active := s.activePairingViewLocked(time.Now().UTC())
	s.mu.Unlock()

	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "pairing_claimed",
		Device:   extractRemoteIP(r),
		Route:    classifyRequestRoute(r, ""),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"lan_url":        lanURL,
		"remote_url":     remoteURL,
		"web_url":        lanURL,
		"pair_uri":       pairURI,
		"pair_code_text": pairText,
		"has_token":      cfg.AuthToken != "",
		"device_name":    cfg.DeviceName,
		"active_code":    active,
	})
}

func (s *Server) handleCreatePairingCode(w http.ResponseWriter, r *http.Request) {
	code, err := generateSixDigitCode()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "PAIRING_GEN_FAILED", err.Error())
		return
	}
	now := time.Now().UTC()
	s.mu.Lock()
	s.pairing = &pairingSession{
		Code:       code,
		ExpiresAt:  now.Add(pairingCodeTTL),
		MaxClaims:  pairingMaxClaims,
		ClaimCount: 0,
	}
	view := s.activePairingViewLocked(now)
	s.mu.Unlock()

	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleDeletePairingCode(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.pairing = nil
	s.mu.Unlock()
	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "pairing_claimed",
		Device:   extractRemoteIP(r),
		Route:    classifyRequestRoute(r, ""),
	})

	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

// handleClaimPairingCode exchanges a short-lived 6-digit pairing code for connection settings
// (including auth_token and optional remote_url). Exempt from auth_token middleware by design.
func (s *Server) handleClaimPairingCode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_JSON", "请求体 JSON 格式错误")
		return
	}
	cleaned := cleanPairingDigits(body.Code)
	if len(cleaned) != 6 {
		writeAPIError(w, http.StatusBadRequest, "INVALID_CODE", "请输入 6 位数字配对码")
		return
	}

	now := time.Now().UTC()
	s.mu.Lock()
	sess := s.pairing
	if sess == nil || now.After(sess.ExpiresAt) || sess.ClaimCount >= sess.MaxClaims {
		s.pairing = nil
		s.mu.Unlock()
		writeAPIError(w, http.StatusNotFound, "PAIRING_EXPIRED", "当前没有有效的临时配对码（请先在服务端网页点击生成）")
		return
	}

	if subtle.ConstantTimeCompare([]byte(cleaned), []byte(sess.Code)) != 1 {
		sess.FailedTries++
		locked := sess.FailedTries >= pairingMaxFailures
		if locked {
			s.pairing = nil
		}
		s.mu.Unlock()
		if locked {
			writeAPIError(w, http.StatusTooManyRequests, "PAIRING_LOCKED", "连续输错次数过多，当前配对码已自动作废，请重新生成")
			return
		}
		writeAPIError(w, http.StatusUnauthorized, "PAIRING_MISMATCH", "配对码不正确，请核对服务端屏幕显示的数字")
		return
	}

	sess.ClaimCount++
	if sess.ClaimCount >= sess.MaxClaims {
		s.pairing = nil
	}
	cfg := s.cfg
	s.mu.Unlock()

	lanURL := s.resolveRequestBaseURL(r)
	if cfg.PublicLANURL != "" {
		lanURL = cfg.PublicLANURL
	}

	s.recordActivity(ActivityEvent{
		Category: "system",
		Action:   "pairing_claimed",
		Device:   extractRemoteIP(r),
		Route:    classifyRequestRoute(r, ""),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"lan_url":        lanURL,
		"remote_url":     cfg.RemoteURL,
		"auth_token":     cfg.AuthToken,
		"device_name":    cfg.DeviceName,
		"server_version": ServerVersion,
	})
}

func (s *Server) buildSettingsResponse() settingsResponse {
	cfg := s.snapshotConfig()
	s.mu.RLock()
	cfgPath := s.cfgPath
	s.mu.RUnlock()

	var envLocked []string
	for _, pair := range [][2]string{
		{"SAVEHUB_AUTH_TOKEN", "auth_token"},
		{"SAVEHUB_LAN_URL", "public_lan_url"},
		{"SAVEHUB_REMOTE_URL", "remote_url"},
		{"SAVEHUB_BACKUP_ENABLED", "backup_enabled"},
		{"SAVEHUB_BACKUP_DIR", "backup_dir"},
	} {
		if strings.TrimSpace(os.Getenv(pair[0])) != "" {
			envLocked = append(envLocked, pair[1])
		}
	}

	return settingsResponse{
		PublicLANURL:        cfg.PublicLANURL,
		RemoteURL:           cfg.RemoteURL,
		AuthToken:           cfg.AuthToken,
		AuthEnabled:         cfg.AuthToken != "",
		DeviceName:          cfg.DeviceName,
		MaxHistory:          cfg.MaxHistory,
		MDNSEnabled:         cfg.MDNS.Enabled,
		MDNSHostname:        cfg.MDNS.Hostname,
		ConfigPath:          cfgPath,
		ConfigWritable:      cfgPath != "",
		EnvLocked:           envLocked,
		PrimaryLANURL:       s.PrimaryLANURL(),
		LANAddresses:        netutil.DetectPhysicalLANAddresses(cfg.Port),
		TailscaleAddrs:      netutil.DetectTailscaleAddresses(cfg.Port),
		BackupEnabled:       cfg.Backup.Enabled,
		BackupDir:           cfg.Backup.Dir,
		BackupIntervalHours: cfg.Backup.IntervalHours,
		BackupKeepCount:     cfg.Backup.KeepCount,
	}
}

func (s *Server) activePairingViewLocked(now time.Time) *activePairingView {
	if s.pairing == nil || now.After(s.pairing.ExpiresAt) || s.pairing.ClaimCount >= s.pairing.MaxClaims {
		s.pairing = nil
		return nil
	}
	remSec := int64(s.pairing.ExpiresAt.Sub(now).Seconds())
	if remSec < 0 {
		remSec = 0
	}
	code := s.pairing.Code
	formatted := code
	if len(code) == 6 {
		formatted = code[:3] + " " + code[3:]
	}
	return &activePairingView{
		Code:            code,
		FormattedCode:   formatted,
		ExpiresAt:       s.pairing.ExpiresAt,
		ExpiresInSec:    remSec,
		RemainingClaims: s.pairing.MaxClaims - s.pairing.ClaimCount,
	}
}

func validateOptionalHTTPURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("必须以 http:// 或 https:// 开头并包含主机地址")
	}
	return trimmed, nil
}

func buildPairingURI(lanURL, remoteURL, token, name string) string {
	q := url.Values{}
	if lanURL != "" {
		q.Set("lan", lanURL)
	}
	if remoteURL != "" {
		q.Set("remote", remoteURL)
	}
	if token != "" {
		q.Set("token", token)
	}
	if name != "" && name != "pc" {
		q.Set("name", name)
	}
	return "savehub://pair?" + q.Encode()
}

func encodePairingCodeText(p pairingPayload) string {
	raw, _ := json.Marshal(p)
	return "SHP1." + base64.RawURLEncoding.EncodeToString(raw)
}

func generateStrongToken() (string, error) {
	var groups [4]string
	max := big.NewInt(int64(len(tokenAlphabet)))
	for g := 0; g < 4; g++ {
		var buf [5]byte
		for i := 0; i < 5; i++ {
			n, err := rand.Int(rand.Reader, max)
			if err != nil {
				return "", err
			}
			buf[i] = tokenAlphabet[n.Int64()]
		}
		groups[g] = string(buf[:])
	}
	return "sh-" + strings.Join(groups[:], "-"), nil
}

func generateSixDigitCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func cleanPairingDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
