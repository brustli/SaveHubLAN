package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"savehub/internal/config"
	"savehub/internal/firewall"
	"savehub/internal/model"
	"savehub/internal/netutil"
	"savehub/internal/server"
	"savehub/internal/sse"
	"savehub/internal/tray"
	"savehub/internal/vault"
	"savehub/internal/watcher"
	"savehub/internal/web"
)

func main() {
	var (
		cfgFlag  = flag.String("config", "", "Path to config.yaml (defaults to executable directory)")
		portFlag = flag.Int("port", 0, "Override listening HTTP port")
		vaultDir = flag.String("vault", "", "Override Vault root directory")
		noTray   = flag.Bool("no-tray", false, "Run headless without Windows System Tray")
		noMDNS   = flag.Bool("no-mdns", false, "Disable mDNS advertising")
	)
	flag.Parse()

	baseDir := resolveBaseDir(*cfgFlag)
	cfgPath := *cfgFlag
	if cfgPath == "" {
		cfgPath = filepath.Join(baseDir, "config.yaml")
	}
	if absCfg, absErr := filepath.Abs(cfgPath); absErr == nil {
		cfgPath = absCfg
	}

	cfg, err := config.LoadOrCreateServerConfig(cfgPath, baseDir)
	if err != nil {
		log.Fatalf("load config failed: %v", err)
	}
	if *portFlag > 0 {
		cfg.Port = *portFlag
	}
	if *vaultDir != "" {
		cfg.VaultDir = *vaultDir
	}
	if *noMDNS {
		cfg.MDNS.Enabled = false
	}

	logCloser := setupLogging(cfg.LogDir)
	defer logCloser()

	log.Printf("=== SaveHub LAN Server %s starting ===", server.ServerVersion)
	log.Printf("Config: %s | Vault: %s", cfgPath, cfg.VaultDir)

	v, err := vault.Open(vault.Config{
		RootDir:       cfg.VaultDir,
		MaxHistory:    cfg.MaxHistory,
		MaxUploadSize: int64(cfg.MaxUploadMB) << 20,
	})
	if err != nil {
		log.Fatalf("open vault failed: %v", err)
	}

	hub := sse.NewHub()
	statePath := filepath.Join(filepath.Dir(cfg.VaultDir), "pc_sync_state.json")
	pcWatcher := watcher.New(cfg.LocalSync, cfg.DeviceName, v, hub, statePath)

	webFS, err := web.StaticFS()
	if err != nil {
		log.Fatalf("load embedded web UI failed: %v", err)
	}

	srv := server.New(cfg, v, hub, pcWatcher, webFS)
	srv.SetConfigPath(cfgPath)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go pcWatcher.Run(ctx)
	srv.StartBackgroundLoops(ctx)

	var mdnsResp *netutil.MDNSResponder
	if cfg.MDNS.Enabled {
		mdnsResp = netutil.StartMDNS(ctx, cfg.MDNS.Hostname, cfg.Port)
		defer mdnsResp.Close()
	}

	addr := fmt.Sprintf("%s:%d", cfg.ListenAddr, cfg.Port)
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("HTTP listening on %s | Primary LAN URL: %s", addr, srv.PrimaryLANURL())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP server error: %v", err)
		}
	}()

	shutdown := func() {
		log.Printf("Shutting down SaveHub LAN Server...")
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = httpServer.Shutdown(shutCtx)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	useTray := runtime.GOOS == "windows" && !*noTray
	if !useTray {
		<-sigCh
		shutdown()
		return
	}

	trayApp := tray.New(tray.StateProvider{
		LocalWebURL: func() string { return fmt.Sprintf("http://127.0.0.1:%d", cfg.Port) },
		LANWebURL:   func() string { return srv.PrimaryLANURL() },
		DeckSummary: func() string {
			d := srv.DeckStatus()
			if !d.Online {
				return "Steam Deck：离线"
			}
			if d.EdenRunning {
				return "Steam Deck：在线（Eden 运行中）"
			}
			return fmt.Sprintf("Steam Deck：在线（%d 秒前）", d.AgoSeconds)
		},
		PCSummary: func() string {
			st := pcWatcher.Status()
			return "PC 本机：" + st.Message
		},
		ConflictCount: func() int { return srv.ConflictCount() },
		CanPauseSync:  func() bool { return pcWatcher.Status().Installed },
		IsSyncPaused:  func() bool { return pcWatcher.IsPaused() },
		TogglePause:   func() { pcWatcher.SetPaused(!pcWatcher.IsPaused()) },
		VaultDir:   cfg.VaultDir,
		LogDir:     cfg.LogDir,
		ConfigPath: cfgPath,
		OnConfigureFirewall: func() error {
			_, err := firewall.ApplyRules(cfg.Port, true)
			return err
		},
		OnQuit: shutdown,
	})

	srv.SetTrayHooks(
		func(game model.GameMeta) {
			trayApp.NotifyBalloon(
				"SaveHub LAN 检测到存档冲突",
				fmt.Sprintf("%s (%s) 存在双端冲突，请点击打开网页比对裁决。", game.EffectiveName(), game.TitleID),
				true,
			)
		},
		func() { trayApp.Refresh() },
	)
	pcWatcher.OnStatusChange(func(_ watcher.Status) { trayApp.Refresh() })

	go func() {
		<-sigCh
		shutdown()
		trayApp.Stop()
	}()

	if err := trayApp.Run(); err != nil {
		log.Printf("tray loop exited with error: %v", err)
		shutdown()
	}
}

func resolveBaseDir(cfgFlag string) string {
	if cfgFlag != "" {
		abs, err := filepath.Abs(cfgFlag)
		if err == nil {
			return filepath.Dir(abs)
		}
	}
	if wd, err := os.Getwd(); err == nil {
		if _, statErr := os.Stat(filepath.Join(wd, "config.yaml")); statErr == nil {
			return wd
		}
		if _, statErr := os.Stat(filepath.Join(wd, "go.mod")); statErr == nil {
			return wd
		}
	}
	exe, err := os.Executable()
	if err == nil {
		exeDir := filepath.Dir(exe)
		if _, statErr := os.Stat(filepath.Join(exeDir, "config.yaml")); statErr == nil {
			return exeDir
		}
		// When running dist\savehub-server.exe from Explorer or Windows boot Run key,
		// prefer parent directory if config.yaml lives at repo root.
		parentDir := filepath.Dir(exeDir)
		if _, statErr := os.Stat(filepath.Join(parentDir, "config.yaml")); statErr == nil {
			return parentDir
		}
		return exeDir
	}
	return "."
}

type safeLogWriter struct {
	file   *os.File
	stdout io.Writer
}

func (w safeLogWriter) Write(p []byte) (int, error) {
	if w.stdout != nil {
		_, _ = w.stdout.Write(p)
	}
	return w.file.Write(p)
}

func setupLogging(logDir string) func() {
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return func() {}
	}
	logFile := filepath.Join(logDir, "server.log")
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return func() {}
	}
	log.SetOutput(safeLogWriter{file: f, stdout: os.Stdout})
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	return func() { _ = f.Close() }
}
