package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"savehub/internal/model"
)

// Client communicates with the PC SaveHub LAN server over direct LAN HTTP/SSE
// (explicitly bypassing HTTP_PROXY so Steam Deck proxy settings never break LAN sync).
type Client struct {
	baseURL    string
	authToken  string
	httpClient *http.Client
	sseClient  *http.Client
}

// SSEMessage represents a parsed event from GET /api/events.
type SSEMessage struct {
	Event string
	Data  string
}

// NewClient constructs a direct-LAN HTTP/SSE client.
func NewClient(baseURL, authToken string) *Client {
	dialer := &net.Dialer{
		Timeout:   3 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	baseTransport := func() *http.Transport {
		return &http.Transport{
			Proxy:                 nil, // Always connect directly to LAN PC server
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          10,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		}
	}

	sseTr := baseTransport()
	sseTr.ResponseHeaderTimeout = 10 * time.Second

	return &Client{
		baseURL:   strings.TrimRight(baseURL, "/"),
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

func (c *Client) addAuth(req *http.Request) {
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}
}

// HeartbeatPayload matches POST /api/agent/heartbeat.
type HeartbeatPayload struct {
	DeviceName  string `json:"device_name"`
	Hostname    string `json:"hostname"`
	EdenRunning bool   `json:"eden_running"`
	SaveRoot    string `json:"save_root"`
	SyncedGames int    `json:"synced_games"`
}

// SendHeartbeat reports agent health & Eden running state to PC server.
func (c *Client) SendHeartbeat(ctx context.Context, payload HeartbeatPayload) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/agent/heartbeat", bytes.NewReader(raw))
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
		return fmt.Errorf("heartbeat HTTP %d", resp.StatusCode)
	}
	return nil
}

// ListGames fetches all Vault games (including ignored/archived so Agent knows what to skip).
func (c *Client) ListGames(ctx context.Context) ([]model.GameMeta, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/games?include_ignored=true&include_archived=true", nil)
	if err != nil {
		return nil, err
	}
	c.addAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("list games HTTP %d", resp.StatusCode)
	}
	var body struct {
		Games []model.GameMeta `json:"games"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	return body.Games, nil
}

// UploadGame streams a canonical ZIP file to POST /api/games/{platform}/{title_id}/upload.
func (c *Client) UploadGame(ctx context.Context, platform, titleID, zipPath, sourceDevice, baseHash string) (model.UploadResult, int, error) {
	f, err := os.Open(zipPath)
	if err != nil {
		return model.UploadResult{}, 0, err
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

	endpoint := fmt.Sprintf("%s/api/games/%s/%s/upload", c.baseURL, platform, titleID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, pr)
	if err != nil {
		return model.UploadResult{}, 0, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c.addAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return model.UploadResult{}, 0, err
	}
	defer resp.Body.Close()

	var result model.UploadResult
	_ = json.NewDecoder(resp.Body).Decode(&result)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusConflict {
		return result, resp.StatusCode, fmt.Errorf("upload %s/%s failed with HTTP %d", platform, titleID, resp.StatusCode)
	}
	return result, resp.StatusCode, nil
}

// DownloadGameFlat downloads a game's latest canonical flat ZIP to dstPath.
func (c *Client) DownloadGameFlat(ctx context.Context, platform, titleID, dstPath string) (contentHash string, revision int, err error) {
	endpoint := fmt.Sprintf("%s/api/games/%s/%s/download?format=flat", c.baseURL, platform, titleID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", 0, err
	}
	c.addAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("download %s/%s HTTP %d", platform, titleID, resp.StatusCode)
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return "", 0, err
	}
	tmp := dstPath + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return "", 0, err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return "", 0, err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	if err := os.Rename(tmp, dstPath); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}

	contentHash = resp.Header.Get("X-Content-Hash")
	revision, _ = strconv.Atoi(resp.Header.Get("X-Revision"))
	return contentHash, revision, nil
}

// StreamSSE connects to GET /api/events and invokes onEvent for every SSE frame until disconnect.
func (c *Client) StreamSSE(ctx context.Context, onEvent func(SSEMessage)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/events", nil)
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
