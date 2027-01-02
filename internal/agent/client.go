package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"savehub/internal/model"
)

// Client communicates with the PC SaveHub LAN server over direct LAN or Tailscale HTTP/SSE
// (explicitly bypassing HTTP_PROXY so Steam Deck proxy settings never break sync) with
// automatic primary + fallback dual-URL failover.
type Client struct {
	mu         sync.RWMutex
	urls       []string
	activeIdx  int
	authToken  string
	deviceName string
	httpClient *http.Client
	sseClient  *http.Client
}

// SSEMessage represents a parsed event from GET /api/events.
type SSEMessage struct {
	Event string
	Data  string
}

// NewClient constructs a direct HTTP/SSE client with a single URL.
func NewClient(baseURL, authToken string) *Client {
	return NewClientWithFallback(baseURL, "", authToken)
}

// NewClientWithFallback constructs a dual-URL HTTP/SSE client supporting automatic LAN + Tailscale failover.
func NewClientWithFallback(primaryURL, fallbackURL, authToken string) *Client {
	dialer := &net.Dialer{
		Timeout:   3 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	baseTransport := func() *http.Transport {
		return &http.Transport{
			Proxy:                 nil, // Always connect directly to LAN / Tailscale PC server
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          10,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		}
	}

	sseTr := baseTransport()
	sseTr.ResponseHeaderTimeout = 10 * time.Second

	var urls []string
	if u := strings.TrimRight(strings.TrimSpace(primaryURL), "/"); u != "" {
		urls = append(urls, u)
	}
	if fb := strings.TrimRight(strings.TrimSpace(fallbackURL), "/"); fb != "" {
		if len(urls) == 0 || urls[0] != fb {
			urls = append(urls, fb)
		}
	}

	return &Client{
		urls:      urls,
		activeIdx: 0,
		authToken: authToken,
		httpClient: &http.Client{
			Transport: baseTransport(),
			Timeout:   90 * time.Second,
		},
		sseClient: &http.Client{
			Transport: sseTr,
			Timeout:   0, // Streaming connection has no overall timeout
		},
	}
}

// ActiveURL returns the currently selected server URL.
func (c *Client) ActiveURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.urls) == 0 {
		return ""
	}
	return c.urls[c.activeIdx]
}

// ProbeBestURL races all configured endpoints in parallel and activates the fastest reachable one.
func (c *Client) ProbeBestURL(ctx context.Context) string {
	c.mu.RLock()
	candidates := append([]string(nil), c.urls...)
	c.mu.RUnlock()

	if len(candidates) == 0 {
		return ""
	}
	if len(candidates) == 1 {
		return candidates[0]
	}

	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	type res struct {
		idx int
		url string
	}
	winCh := make(chan res, len(candidates))
	var wg sync.WaitGroup
	for i, u := range candidates {
		wg.Add(1)
		go func(idx int, base string) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, base+"/api/health", nil)
			if err != nil {
				return
			}
			c.addAuth(req)
			resp, err := c.httpClient.Do(req)
			if err != nil {
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusUnauthorized {
				select {
				case winCh <- res{idx: idx, url: base}:
					cancel()
				default:
				}
			}
		}(i, u)
	}
	go func() {
		wg.Wait()
		close(winCh)
	}()

	if w, ok := <-winCh; ok {
		c.setActiveIdx(w.idx)
		return w.url
	}
	return c.ActiveURL()
}

func (c *Client) setActiveIdx(idx int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if idx >= 0 && idx < len(c.urls) && idx != c.activeIdx {
		log.Printf("[agent] switched active server endpoint -> %s", c.urls[idx])
		c.activeIdx = idx
	}
}

func (c *Client) orderedIndices() []int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	n := len(c.urls)
	if n == 0 {
		return nil
	}
	order := make([]int, 0, n)
	order = append(order, c.activeIdx)
	for i := 0; i < n; i++ {
		if i != c.activeIdx {
			order = append(order, i)
		}
	}
	return order
}

func (c *Client) urlAt(idx int) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.urls[idx]
}

// httpStatusError indicates the server WAS reachable and returned a non-2xx HTTP status,
// so failover should not treat an auth or client error as a dead endpoint.
type httpStatusError struct {
	code int
	msg  string
}

func (e *httpStatusError) Error() string { return e.msg }

func isServerReachableErr(err error) bool {
	var se *httpStatusError
	return errors.As(err, &se)
}

func (c *Client) callWithFailover(ctx context.Context, fn func(baseURL string) error) error {
	indices := c.orderedIndices()
	if len(indices) == 0 {
		return errors.New("no server URL configured")
	}
	var lastErr error
	for _, idx := range indices {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		base := c.urlAt(idx)
		err := fn(base)
		if err == nil {
			c.setActiveIdx(idx)
			return nil
		}
		lastErr = err
		if isServerReachableErr(err) {
			c.setActiveIdx(idx)
			return err
		}
	}
	return lastErr
}

// SetDeviceName attaches X-Device-Name to outgoing HTTP requests for server-side device tracking.
func (c *Client) SetDeviceName(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deviceName = strings.TrimSpace(name)
}

func (c *Client) addAuth(req *http.Request) {
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}
	c.mu.RLock()
	dev := c.deviceName
	c.mu.RUnlock()
	if dev != "" {
		req.Header.Set("X-Device-Name", dev)
	}
}

// HeartbeatPayload matches POST /api/agent/heartbeat.
type HeartbeatPayload struct {
	DeviceName   string `json:"device_name"`
	Hostname     string `json:"hostname"`
	Version      string `json:"version,omitempty"`
	OS           string `json:"os,omitempty"`
	Arch         string `json:"arch,omitempty"`
	ActiveURL    string `json:"active_url,omitempty"`
	BinarySHA256 string `json:"binary_sha256,omitempty"`
	EdenRunning  bool   `json:"eden_running"`
	SaveRoot     string `json:"save_root"`
	SyncedGames  int    `json:"synced_games"`
}

// AgentMeta matches GET /api/agent/meta.
type AgentMeta struct {
	Available     bool      `json:"available"`
	ServerVersion string    `json:"server_version"`
	Arch          string    `json:"arch"`
	Size          int64     `json:"size"`
	SHA256        string    `json:"sha256"`
	ModTime       time.Time `json:"mod_time"`
}

// FetchAgentMeta retrieves server-hosted savehub-agent binary metadata (version + SHA-256).
func (c *Client) FetchAgentMeta(ctx context.Context) (AgentMeta, error) {
	var meta AgentMeta
	err := c.callWithFailover(ctx, func(baseURL string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/agent/meta", nil)
		if err != nil {
			return err
		}
		c.addAuth(req)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return &httpStatusError{code: resp.StatusCode, msg: fmt.Sprintf("agent meta HTTP %d", resp.StatusCode)}
		}
		return json.NewDecoder(resp.Body).Decode(&meta)
	})
	return meta, err
}

// DownloadAgentBinary downloads /downloads/savehub-agent to dstPath.
func (c *Client) DownloadAgentBinary(ctx context.Context, dstPath string) error {
	return c.callWithFailover(ctx, func(baseURL string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/downloads/savehub-agent", nil)
		if err != nil {
			return err
		}
		c.addAuth(req)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return &httpStatusError{code: resp.StatusCode, msg: fmt.Sprintf("download agent binary HTTP %d", resp.StatusCode)}
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, resp.Body); err != nil {
			_ = out.Close()
			_ = os.Remove(dstPath)
			return err
		}
		return out.Close()
	})
}

// SendHeartbeat reports agent health & Eden running state to PC server.
func (c *Client) SendHeartbeat(ctx context.Context, payload HeartbeatPayload) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return c.callWithFailover(ctx, func(baseURL string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/agent/heartbeat", bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		c.addAuth(req)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return &httpStatusError{code: resp.StatusCode, msg: fmt.Sprintf("heartbeat HTTP %d", resp.StatusCode)}
		}
		return nil
	})
}

// ListGames fetches all Vault games (including ignored/archived so Agent knows what to skip).
func (c *Client) ListGames(ctx context.Context) ([]model.GameMeta, error) {
	var games []model.GameMeta
	err := c.callWithFailover(ctx, func(baseURL string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/games?include_ignored=true&include_archived=true", nil)
		if err != nil {
			return err
		}
		c.addAuth(req)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return &httpStatusError{code: resp.StatusCode, msg: fmt.Sprintf("list games HTTP %d", resp.StatusCode)}
		}
		var body struct {
			Games []model.GameMeta `json:"games"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return err
		}
		games = body.Games
		return nil
	})
	return games, err
}

// UploadGame streams a canonical ZIP file to POST /api/games/{platform}/{title_id}/upload.
func (c *Client) UploadGame(ctx context.Context, platform, titleID, zipPath, sourceDevice, baseHash string) (model.UploadResult, int, error) {
	var outRes model.UploadResult
	var outCode int
	err := c.callWithFailover(ctx, func(baseURL string) error {
		f, err := os.Open(zipPath)
		if err != nil {
			return err
		}
		defer f.Close()

		pr, pw := io.Pipe()
		mw := multipart.NewWriter(pw)

		go func() {
			var writeErr error
			defer func() {
				_ = mw.Close()
				if writeErr != nil {
					_ = pw.CloseWithError(writeErr)
				} else {
					_ = pw.Close()
				}
			}()

			if err := mw.WriteField("source_device", sourceDevice); err != nil {
				writeErr = err
				return
			}
			if baseHash != "" {
				if err := mw.WriteField("base_hash", baseHash); err != nil {
					writeErr = err
					return
				}
			}
			fw, err := mw.CreateFormFile("file", filepath.Base(zipPath))
			if err != nil {
				writeErr = err
				return
			}
			if _, err := io.Copy(fw, f); err != nil {
				writeErr = err
				return
			}
		}()

		endpoint := fmt.Sprintf("%s/api/games/%s/%s/upload", baseURL, platform, titleID)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, pr)
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		c.addAuth(req)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()

		var result model.UploadResult
		_ = json.NewDecoder(resp.Body).Decode(&result)
		outRes = result
		outCode = resp.StatusCode
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusConflict {
			return &httpStatusError{
				code: resp.StatusCode,
				msg:  fmt.Sprintf("upload %s/%s failed with HTTP %d", platform, titleID, resp.StatusCode),
			}
		}
		return nil
	})
	return outRes, outCode, err
}

// DownloadGameFlat downloads a game's latest canonical flat ZIP to dstPath.
func (c *Client) DownloadGameFlat(ctx context.Context, platform, titleID, dstPath string) (contentHash string, revision int, err error) {
	err = c.callWithFailover(ctx, func(baseURL string) error {
		endpoint := fmt.Sprintf("%s/api/games/%s/%s/download?format=flat", baseURL, platform, titleID)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		c.addAuth(req)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return &httpStatusError{
				code: resp.StatusCode,
				msg:  fmt.Sprintf("download %s/%s HTTP %d", platform, titleID, resp.StatusCode),
			}
		}

		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		tmp := dstPath + ".tmp"
		out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, resp.Body); err != nil {
			_ = out.Close()
			_ = os.Remove(tmp)
			return err
		}
		if err := out.Close(); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, dstPath); err != nil {
			_ = os.Remove(tmp)
			return err
		}

		contentHash = resp.Header.Get("X-Content-Hash")
		revision, _ = strconv.Atoi(resp.Header.Get("X-Revision"))
		return nil
	})
	return contentHash, revision, err
}

// StreamSSE connects to GET /api/events and invokes onEvent for every SSE frame until disconnect.
func (c *Client) StreamSSE(ctx context.Context, onEvent func(SSEMessage)) error {
	baseURL := c.ProbeBestURL(ctx)
	if baseURL == "" {
		return errors.New("no server URL configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	c.addAuth(req)

	resp, err := c.sseClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SSE HTTP %d", resp.StatusCode)
	}

	reader := bufio.NewReaderSize(resp.Body, 32*1024)
	var curEvent string
	var dataLines []string

	// Watchdog: PC server sends ": keepalive" every 20s. If nothing arrives for 50s
	// (e.g. half-open TCP socket after Steam Deck sleep or PC restart), close body to force reconnect.
	const idleTimeout = 50 * time.Second
	activityCh := make(chan struct{}, 1)
	stopWatchdog := make(chan struct{})
	defer close(stopWatchdog)
	go func() {
		timer := time.NewTimer(idleTimeout)
		defer timer.Stop()
		for {
			select {
			case <-stopWatchdog:
				return
			case <-ctx.Done():
				_ = resp.Body.Close()
				return
			case <-activityCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(idleTimeout)
			case <-timer.C:
				_ = resp.Body.Close()
				return
			}
		}
	}()

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		select {
		case activityCh <- struct{}{}:
		default:
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if curEvent != "" || len(dataLines) > 0 {
				onEvent(SSEMessage{
					Event: curEvent,
					Data:  strings.Join(dataLines, "\n"),
				})
				curEvent = ""
				dataLines = nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
}
