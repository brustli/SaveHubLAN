package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"savehub/internal/config"
	"savehub/internal/model"
	"savehub/internal/sse"
	"savehub/internal/vault"
	"savehub/internal/watcher"
	"savehub/internal/web"
)

func TestServerFullRESTWorkflowAndWebUI(t *testing.T) {
	base := t.TempDir()
	cfg := config.DefaultServerConfig(base)
	cfg.LocalSync.Mode = "disabled"

	v, err := vault.Open(vault.Config{RootDir: cfg.VaultDir, MaxHistory: 10})
	if err != nil {
		t.Fatal(err)
	}
	hub := sse.NewHub()
	w := watcher.New(cfg.LocalSync, "pc", v, hub, filepath.Join(base, "state.json"))
	webFS, err := web.StaticFS()
	if err != nil {
		t.Fatal(err)
	}

	srv := New(cfg, v, hub, w, webFS)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Embedded Web UI serves cleanly.
	resp, err := http.Get(ts.URL + "/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / failed: status=%v err=%v", resp, err)
	}
	htmlBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(htmlBytes), "SaveHub LAN") {
		t.Fatalf("index.html missing SaveHub LAN title")
	}

	// 2. Health endpoint reports vault_only mode & TitleDB count.
	var health HealthResponse
	mustGetJSON(t, ts.URL+"/api/health", &health)
	if health.PCWatcher.Mode != "vault_only" || health.TitleDBCount < 30 {
		t.Fatalf("unexpected health: %+v", health)
	}

	// 3. Auto-upload Android Eden ZIP -> creates 01007300020FA000 (异界锁链) rev1.
	z1 := buildZipBytes(t, map[string]string{
		"01007300020FA000/GameData.dat":   "astral-v1",
		"01007300020FA000/SlotData_0.dat": "slot0-v1",
	})
	up1, code1 := postZip(t, ts.URL+"/api/upload/auto", "astral.zip", z1, map[string]string{
		"source_device": "android",
	})
	if code1 != http.StatusCreated || up1.Game.TitleID != "01007300020FA000" || up1.Game.DisplayName != "异界锁链" {
		t.Fatalf("unexpected auto-upload: code=%d res=%+v", code1, up1)
	}

	// 4. Auto-upload with matching base_hashes JSON fast-forwards cleanly to rev2!
	z2 := buildZipBytes(t, map[string]string{
		"01007300020FA000/GameData.dat":   "astral-v2",
		"01007300020FA000/SlotData_0.dat": "slot0-v2",
	})
	bhJSON, _ := json.Marshal(map[string]string{"eden:01007300020FA000": up1.Game.ContentHash})
	up2, code2 := postZip(t, ts.URL+"/api/upload/auto", "astral_v2.zip", z2, map[string]string{
		"source_device": "android",
		"base_hashes":   string(bhJSON),
	})
	if code2 != http.StatusOK || up2.Outcome != model.OutcomeFastForward || up2.Game.Revision != 2 {
		t.Fatalf("expected fast-forward rev2 via base_hashes, got code=%d res=%+v", code2, up2)
	}

	// 5. Cross-game mismatch upload returns 400 TITLE_ID_MISMATCH.
	zeldaZip := buildZipBytes(t, map[string]string{"0100F2C0115B6000/save.bin": "zelda"})
	_, codeBad := postZip(t, ts.URL+"/api/games/eden/01007300020FA000/upload", "zelda.zip", zeldaZip, map[string]string{
		"source_device": "android",
		"base_hash":     up2.Game.ContentHash,
	})
	if codeBad != http.StatusBadRequest {
		t.Fatalf("expected 400 on cross-game upload, got %d", codeBad)
	}

	// 6. Stale base_hash upload triggers 409 Conflict -> resolve via API.
	zDeck := buildZipBytes(t, map[string]string{"GameData.dat": "deck-offline-branch"})
	upConf, codeConf := postZip(t, ts.URL+"/api/games/eden/01007300020FA000/upload", "deck.zip", zDeck, map[string]string{
		"source_device": "steam-deck",
		"base_hash":     up1.Game.ContentHash,
	})
	if codeConf != http.StatusConflict || upConf.Conflict == nil {
		t.Fatalf("expected 409 Conflict, got code=%d res=%+v", codeConf, upConf)
	}

	// Resolve conflict choosing conflict version.
	resBody := `{"conflict_id":"` + upConf.Conflict.ID + `","action":"use_conflict"}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/games/eden/01007300020FA000/resolve-conflict", strings.NewReader(resBody))
	req.Header.Set("Content-Type", "application/json")
	rResp, err := http.DefaultClient.Do(req)
	if err != nil || rResp.StatusCode != http.StatusOK {
		t.Fatalf("resolve-conflict failed: %v %v", rResp, err)
	}
	var resolved model.GameMeta
	_ = json.NewDecoder(rResp.Body).Decode(&resolved)
	rResp.Body.Close()
	if resolved.Revision != 3 || resolved.Status != model.StatusSynced {
		t.Fatalf("expected rev3 synced after resolve, got %+v", resolved)
	}

	// 7. Download in eden_android format returns X-Content-Hash and <TitleID>/ prefix.
	dlResp, err := http.Get(ts.URL + "/api/games/eden/01007300020FA000/download?format=eden_android")
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download failed: %v %v", dlResp, err)
	}
	if dlResp.Header.Get("X-Content-Hash") != resolved.ContentHash || dlResp.Header.Get("X-Revision") != "3" {
		t.Fatalf("unexpected download headers: hash=%s rev=%s", dlResp.Header.Get("X-Content-Hash"), dlResp.Header.Get("X-Revision"))
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	zr, err := zip.NewReader(bytes.NewReader(dlBytes), int64(len(dlBytes)))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != "01007300020FA000/GameData.dat" {
		t.Fatalf("unexpected eden_android download contents: err=%v files=%d", err, len(zr.File))
	}

	// 7b. Single history snapshot download returns valid ZIP & rejects nonexistent files.
	var histResp model.HistoryResponse
	mustGetJSON(t, ts.URL+"/api/games/eden/01007300020FA000/history", &histResp)
	if len(histResp.History) == 0 {
		t.Fatalf("expected non-empty history after updates/resolve")
	}
	firstHist := histResp.History[0]
	hDlResp, err := http.Get(ts.URL + "/api/games/eden/01007300020FA000/history/" + firstHist.Filename + "/download?format=eden_android")
	if err != nil || hDlResp.StatusCode != http.StatusOK {
		t.Fatalf("history download failed: resp=%v err=%v", hDlResp, err)
	}
	if hDlResp.Header.Get("X-Content-Hash") != firstHist.ContentHash {
		t.Fatalf("history download hash header mismatch: got=%s want=%s", hDlResp.Header.Get("X-Content-Hash"), firstHist.ContentHash)
	}
	hBytes, _ := io.ReadAll(hDlResp.Body)
	hDlResp.Body.Close()
	hzr, err := zip.NewReader(bytes.NewReader(hBytes), int64(len(hBytes)))
	if err != nil || len(hzr.File) == 0 || !strings.HasPrefix(hzr.File[0].Name, "01007300020FA000/") {
		t.Fatalf("unexpected history download zip: err=%v files=%d", err, len(hzr.File))
	}
	hMissResp, err := http.Get(ts.URL + "/api/games/eden/01007300020FA000/history/does_not_exist.zip/download")
	if err != nil || hMissResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing history file, got %v %v", hMissResp, err)
	}
	hMissResp.Body.Close()

	// 8. Steam Deck heartbeat updates health deck_agent.online = true.
	hbResp, err := http.Post(ts.URL+"/api/agent/heartbeat", "application/json",
		strings.NewReader(`{"device_name":"steam-deck","hostname":"steamdeck","eden_running":false,"synced_games":1}`))
	if err != nil || hbResp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat failed: %v %v", hbResp, err)
	}
	hbResp.Body.Close()
	mustGetJSON(t, ts.URL+"/api/health", &health)
	if !health.DeckAgent.Online || health.DeckAgent.SyncedGames != 1 {
		t.Fatalf("expected Deck online in health, got %+v", health.DeckAgent)
	}

	// 9. QR SVG & Deck install script endpoints work cleanly.
	qrResp, err := http.Get(ts.URL + "/api/qr.svg")
	if err != nil || qrResp.StatusCode != http.StatusOK || !strings.Contains(qrResp.Header.Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("QR SVG endpoint failed: %v %v", qrResp, err)
	}
	qrResp.Body.Close()

	shResp, err := http.Get(ts.URL + "/install-deck.sh")
	if err != nil || shResp.StatusCode != http.StatusOK {
		t.Fatalf("install-deck.sh failed: %v %v", shResp, err)
	}
	shBytes, _ := io.ReadAll(shResp.Body)
	shResp.Body.Close()
	if !strings.Contains(string(shBytes), "savehub-agent.service") {
		t.Fatalf("install-deck.sh missing systemd unit")
	}
}

func TestServerOptionalAuthToken(t *testing.T) {
	base := t.TempDir()
	cfg := config.DefaultServerConfig(base)
	cfg.AuthToken = "top-secret-token"
	cfg.LocalSync.Mode = "disabled"

	v, err := vault.Open(vault.Config{RootDir: cfg.VaultDir})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, v, sse.NewHub(), nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/games")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %v %v", resp, err)
	}
	resp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/games", nil)
	req.Header.Set("Authorization", "Bearer top-secret-token")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with Bearer token, got %v %v", resp2, err)
	}
	resp2.Body.Close()
}

func TestServerLiveSettingsPersistenceAndPairingFlow(t *testing.T) {
	base := t.TempDir()
	cfgPath := filepath.Join(base, "config.yaml")
	cfg, err := config.LoadOrCreateServerConfig(cfgPath, base)
	if err != nil {
		t.Fatal(err)
	}
	cfg.LocalSync.Mode = "disabled"

	v, err := vault.Open(vault.Config{RootDir: cfg.VaultDir})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, v, sse.NewHub(), nil, nil)
	srv.SetConfigPath(cfgPath)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Update public_lan_url, remote_url, and auth_token via PUT /api/settings.
	putBody := `{"public_lan_url":"http://192.168.0.101:8765","remote_url":"http://100.78.105.103:8765","auth_token":"sh-TEST1-TEST2-TEST3-TEST4"}`
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/settings", strings.NewReader(putBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/settings failed: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Verify auth_token took effect immediately without restart & persisted to config.yaml.
	unauthResp, err := http.Get(ts.URL + "/api/games")
	if err != nil || unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after enabling auth_token live, got %v %v", unauthResp, err)
	}
	unauthResp.Body.Close()

	reloaded, err := config.LoadOrCreateServerConfig(cfgPath, base)
	if err != nil || reloaded.AuthToken != "sh-TEST1-TEST2-TEST3-TEST4" || reloaded.RemoteURL != "http://100.78.105.103:8765" || reloaded.PublicLANURL != "http://192.168.0.101:8765" {
		t.Fatalf("settings were not persisted to config.yaml: %+v err=%v", reloaded, err)
	}

	// 2. Authenticated /api/pairing/info returns QR-ready savehub://pair URI & SHP1 code.
	infoReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/pairing/info", nil)
	infoReq.Header.Set("Authorization", "Bearer sh-TEST1-TEST2-TEST3-TEST4")
	infoResp, err := http.DefaultClient.Do(infoReq)
	if err != nil || infoResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/pairing/info failed: %v %v", infoResp, err)
	}
	var pInfo struct {
		PairURI      string `json:"pair_uri"`
		PairCodeText string `json:"pair_code_text"`
		RemoteURL    string `json:"remote_url"`
	}
	_ = json.NewDecoder(infoResp.Body).Decode(&pInfo)
	infoResp.Body.Close()
	if !strings.HasPrefix(pInfo.PairURI, "savehub://pair?") || !strings.HasPrefix(pInfo.PairCodeText, "SHP1.") || pInfo.RemoteURL != "http://100.78.105.103:8765" {
		t.Fatalf("unexpected pairing info: %+v", pInfo)
	}

	// QR endpoint encodes full pairing URI cleanly via upgraded V7..V9 QR encoder.
	qrReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/qr.svg?text="+strings.ReplaceAll(pInfo.PairURI, "&", "%26"), nil)
	qrReq.Header.Set("Authorization", "Bearer sh-TEST1-TEST2-TEST3-TEST4")
	qrResp, err := http.DefaultClient.Do(qrReq)
	if err != nil || qrResp.StatusCode != http.StatusOK {
		t.Fatalf("QR SVG for pairing URI failed: %v %v", qrResp, err)
	}
	qrResp.Body.Close()

	// 3. Create 6-digit pairing code and claim it UNAUTHENTICATED (new device bootstrap).
	createReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/pairing/create", nil)
	createReq.Header.Set("Authorization", "Bearer sh-TEST1-TEST2-TEST3-TEST4")
	createResp, err := http.DefaultClient.Do(createReq)
	if err != nil || createResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/pairing/create failed: %v %v", createResp, err)
	}
	var created struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(createResp.Body).Decode(&created)
	createResp.Body.Close()
	if len(created.Code) != 6 {
		t.Fatalf("expected 6-digit code, got %q", created.Code)
	}

	// Wrong code rejected with 401.
	badClaim, err := http.Post(ts.URL+"/api/pairing/claim", "application/json", strings.NewReader(`{"code":"000000"}`))
	if err != nil || badClaim.StatusCode != http.StatusUnauthorized {
		if created.Code != "000000" {
			t.Fatalf("expected 401 on wrong pairing code, got %v %v", badClaim, err)
		}
	}
	if badClaim != nil {
		badClaim.Body.Close()
	}

	// Correct code (even with space formatting) succeeds WITHOUT Bearer token!
	formatted := created.Code[:3] + " " + created.Code[3:]
	goodClaim, err := http.Post(ts.URL+"/api/pairing/claim", "application/json", strings.NewReader(`{"code":"`+formatted+`"}`))
	if err != nil || goodClaim.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/pairing/claim failed: %v %v", goodClaim, err)
	}
	var claimed struct {
		LANURL    string `json:"lan_url"`
		RemoteURL string `json:"remote_url"`
		AuthToken string `json:"auth_token"`
	}
	_ = json.NewDecoder(goodClaim.Body).Decode(&claimed)
	goodClaim.Body.Close()
	if claimed.AuthToken != "sh-TEST1-TEST2-TEST3-TEST4" || claimed.RemoteURL != "http://100.78.105.103:8765" || claimed.LANURL != "http://192.168.0.101:8765" {
		t.Fatalf("unexpected claimed pairing config: %+v", claimed)
	}

	// 4. Steam Deck graphical toolbox & .desktop launcher are public (no token leak!) even when auth_token is set.
	tbResp, err := http.Get(ts.URL + "/downloads/savehub-deck-toolbox.sh")
	if err != nil || tbResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /downloads/savehub-deck-toolbox.sh failed: %v %v", tbResp, err)
	}
	tbBytes, _ := io.ReadAll(tbResp.Body)
	tbResp.Body.Close()
	if !strings.Contains(string(tbBytes), "action_install_tailscale") || !strings.Contains(string(tbBytes), "kdialog") {
		t.Fatalf("deck toolbox script missing expected kdialog/tailscale content")
	}

	deskResp, err := http.Get(ts.URL + "/downloads/SaveHub-Deck-Toolbox.desktop")
	if err != nil || deskResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /downloads/SaveHub-Deck-Toolbox.desktop failed: %v %v", deskResp, err)
	}
	deskBytes, _ := io.ReadAll(deskResp.Body)
	deskResp.Body.Close()
	deskStr := string(deskBytes)
	if !strings.Contains(deskStr, "[Desktop Entry]") || !strings.Contains(deskStr, "http://192.168.0.101:8765") {
		t.Fatalf("unexpected .desktop content: %s", deskStr)
	}
	if strings.Contains(deskStr, "sh-TEST1-TEST2-TEST3-TEST4") {
		t.Fatalf(".desktop launcher must NEVER embed auth_token secret")
	}

	// 5. Firewall status endpoint responds cleanly & rejects remote POST apply attempts.
	fwReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/system/firewall", nil)
	fwReq.Header.Set("Authorization", "Bearer sh-TEST1-TEST2-TEST3-TEST4")
	fwResp, err := http.DefaultClient.Do(fwReq)
	if err != nil || fwResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/system/firewall failed: %v %v", fwResp, err)
	}
	fwResp.Body.Close()

	remoteRec := httptest.NewRecorder()
	remotePost := httptest.NewRequest(http.MethodPost, "/api/system/firewall", strings.NewReader(`{"include_tailscale":true}`))
	remotePost.Header.Set("Authorization", "Bearer sh-TEST1-TEST2-TEST3-TEST4")
	remotePost.RemoteAddr = "192.168.0.200:54321"
	srv.Handler().ServeHTTP(remoteRec, remotePost)
	if remoteRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 LOCAL_ONLY for non-loopback firewall apply, got %d", remoteRec.Code)
	}
}

func mustGetJSON(t *testing.T, url string, dst any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s returned %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		t.Fatalf("decode %s failed: %v", url, err)
	}
}

func postZip(t *testing.T, url, filename string, zipBytes []byte, fields map[string]string) (model.UploadResult, int) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(zipBytes); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(url, mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatalf("POST %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	var res model.UploadResult
	_ = json.NewDecoder(resp.Body).Decode(&res)
	return res, resp.StatusCode
}

func buildZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     name,
			Method:   zip.Store,
			Modified: time.Now().UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
