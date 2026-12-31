//go:build windows

package tray

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

const (
	wmDestroy     = 0x0002
	wmCommand     = 0x0111
	wmUser        = 0x0400
	wmTrayIcon    = wmUser + 1
	wmRefreshUI   = wmUser + 2
	wmLButtonDbl  = 0x0203
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo    = 0x00000001
	niifWarning = 0x00000002

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	mfChecked   = 0x00000008
	mfGrayed    = 0x00000001

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	cmdOpenWeb    = 1001
	cmdCopyURL    = 1002
	cmdOpenVault  = 1003
	cmdOpenLogs   = 1004
	cmdToggleSync = 1005
	cmdAutoStart  = 1006
	cmdFirewall   = 1007
	cmdQuit       = 1099
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassExW      = user32.NewProc("RegisterClassExW")
	procCreateWindowExW       = user32.NewProc("CreateWindowExW")
	procDefWindowProcW        = user32.NewProc("DefWindowProcW")
	procGetMessageW           = user32.NewProc("GetMessageW")
	procTranslateMessage      = user32.NewProc("TranslateMessage")
	procDispatchMessageW      = user32.NewProc("DispatchMessageW")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	procAppendMenuW           = user32.NewProc("AppendMenuW")
	procDestroyMenu           = user32.NewProc("DestroyMenu")
	procTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procGetCursorPos          = user32.NewProc("GetCursorPos")
	procCreateIconFromResEx   = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon           = user32.NewProc("DestroyIcon")
	procOpenClipboard         = user32.NewProc("OpenClipboard")
	procEmptyClipboard        = user32.NewProc("EmptyClipboard")
	procSetClipboardData      = user32.NewProc("SetClipboardData")
	procCloseClipboard        = user32.NewProc("CloseClipboard")
	procShellNotifyIconW      = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW      = kernel32.NewProc("GetModuleHandleW")
	procGlobalAlloc           = kernel32.NewProc("GlobalAlloc")
	procGlobalLock            = kernel32.NewProc("GlobalLock")
	procGlobalUnlock          = kernel32.NewProc("GlobalUnlock")
)

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type point struct {
	X int32
	Y int32
}

type msgStruct struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type notifyIconDataW struct {
	CbSize           uint32
	Hwnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

// StateProvider supplies live status strings and callbacks for the Windows System Tray.
type StateProvider struct {
	LocalWebURL  func() string
	LANWebURL    func() string
	DeckSummary  func() string
	PCSummary    func() string
	ConflictCount func() int
	CanPauseSync func() bool
	IsSyncPaused func() bool
	TogglePause  func()
	VaultDir            string
	LogDir              string
	ConfigPath          string
	OnConfigureFirewall func() error
	OnQuit              func()
}

// App manages the pure-Go Win32 system tray icon and popup menu.
type App struct {
	provider   StateProvider
	mu         sync.Mutex
	hwnd       uintptr
	iconNormal uintptr
	iconWarn   uintptr
	closed     bool
}

var (
	activeAppMu sync.RWMutex
	activeApp   *App
)

// New creates a Windows System Tray controller.
func New(provider StateProvider) *App {
	return &App{provider: provider}
}

// Run starts the Win32 tray message loop on an OS-locked thread and blocks until Exit.
func (a *App) Run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	a.iconNormal = createCircleIcon(color.RGBA{R: 16, G: 185, B: 129, A: 255}, color.RGBA{R: 6, G: 78, B: 59, A: 255})
	a.iconWarn = createCircleIcon(color.RGBA{R: 245, G: 158, B: 11, A: 255}, color.RGBA{R: 185, G: 28, B: 28, A: 255})
	defer func() {
		if a.iconNormal != 0 {
			procDestroyIcon.Call(a.iconNormal)
		}
		if a.iconWarn != 0 {
			procDestroyIcon.Call(a.iconWarn)
		}
	}()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("SaveHubLANTrayWindow")
	wndProc := syscall.NewCallback(trayWndProc)

	wc := wndClassExW{
		Size:      uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:   wndProc,
		Instance:  hInst,
		ClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0, 0, 0, 0, 0, 0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed: %v", err)
	}

	a.mu.Lock()
	a.hwnd = hwnd
	a.mu.Unlock()

	activeAppMu.Lock()
	activeApp = a
	activeAppMu.Unlock()
	defer func() {
		activeAppMu.Lock()
		if activeApp == a {
			activeApp = nil
		}
		activeAppMu.Unlock()
	}()

	a.addIcon()
	defer a.removeIcon()

	var m msgStruct
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

// Refresh schedules a tray icon/tooltip refresh from any goroutine.
func (a *App) Refresh() {
	if a == nil {
		return
	}
	a.mu.Lock()
	hwnd := a.hwnd
	closed := a.closed
	a.mu.Unlock()
	if hwnd != 0 && !closed {
		procPostMessageW.Call(hwnd, wmRefreshUI, 0, 0)
	}
}

// NotifyBalloon shows a Windows tray balloon notification (e.g. on conflict detected).
func (a *App) NotifyBalloon(title, message string, warning bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	hwnd := a.hwnd
	closed := a.closed
	a.mu.Unlock()
	if hwnd == 0 || closed {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = hwnd
	nid.UID = 1
	nid.UFlags = nifInfo | nifIcon | nifTip
	if a.provider.ConflictCount != nil && a.provider.ConflictCount() > 0 {
		nid.HIcon = a.iconWarn
	} else {
		nid.HIcon = a.iconNormal
	}
	copyUTF16(nid.SzTip[:], a.buildTooltip())
	copyUTF16(nid.SzInfoTitle[:], title)
	copyUTF16(nid.SzInfo[:], message)
	if warning {
		nid.DwInfoFlags = niifWarning
	} else {
		nid.DwInfoFlags = niifInfo
	}
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

// Stop exits the tray message loop cleanly.
func (a *App) Stop() {
	if a == nil {
		return
	}
	a.mu.Lock()
	hwnd := a.hwnd
	a.closed = true
	a.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmDestroy, 0, 0)
	}
}

func (a *App) addIcon() {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = a.hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayIcon
	nid.HIcon = a.currentIcon()
	copyUTF16(nid.SzTip[:], a.buildTooltip())
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func (a *App) modifyIcon() {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = a.hwnd
	nid.UID = 1
	nid.UFlags = nifIcon | nifTip
	nid.HIcon = a.currentIcon()
	copyUTF16(nid.SzTip[:], a.buildTooltip())
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (a *App) removeIcon() {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = a.hwnd
	nid.UID = 1
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (a *App) currentIcon() uintptr {
	if a.provider.ConflictCount != nil && a.provider.ConflictCount() > 0 {
		return a.iconWarn
	}
	return a.iconNormal
}

func (a *App) buildTooltip() string {
	lanURL := ""
	if a.provider.LANWebURL != nil {
		lanURL = a.provider.LANWebURL()
	}
	conflicts := 0
	if a.provider.ConflictCount != nil {
		conflicts = a.provider.ConflictCount()
	}
	if conflicts > 0 {
		return fmt.Sprintf("SaveHub LAN (%d 个冲突待处理) · %s", conflicts, lanURL)
	}
	return fmt.Sprintf("SaveHub LAN 运行中 · %s", lanURL)
}

func (a *App) showPopupMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	appendItem := func(flags uintptr, id uintptr, text string) {
		p, _ := syscall.UTF16PtrFromString(text)
		procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
	}

	lanURL := a.provider.LANWebURL()
	appendItem(mfString|mfGrayed, 0, "运行中 · "+lanURL)
	if a.provider.DeckSummary != nil {
		appendItem(mfString|mfGrayed, 0, a.provider.DeckSummary())
	}
	if a.provider.PCSummary != nil {
		appendItem(mfString|mfGrayed, 0, a.provider.PCSummary())
	}
	if a.provider.ConflictCount != nil {
		if c := a.provider.ConflictCount(); c > 0 {
			appendItem(mfString|mfGrayed, 0, fmt.Sprintf("⚠ 存在 %d 个冲突，请打开网页处理", c))
		}
	}
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)

	appendItem(mfString, cmdOpenWeb, "打开 Web 管理页")
	appendItem(mfString, cmdCopyURL, "复制局域网访问地址")
	appendItem(mfString, cmdOpenVault, "打开 Vault 存档目录")
	appendItem(mfString, cmdOpenLogs, "打开日志目录")

	if a.provider.CanPauseSync != nil && a.provider.CanPauseSync() {
		label := "暂停 PC 本机同步"
		if a.provider.IsSyncPaused != nil && a.provider.IsSyncPaused() {
			label = "恢复 PC 本机同步"
		}
		appendItem(mfString, cmdToggleSync, label)
	}

	if a.provider.OnConfigureFirewall != nil {
		appendItem(mfString, cmdFirewall, "一键配置 Windows 防火墙 (局域网 + Tailscale)")
	}

	autoFlags := uintptr(mfString)
	if IsAutoStartEnabled() {
		autoFlags |= mfChecked
	}
	appendItem(autoFlags, cmdAutoStart, "开机自动启动")

	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendItem(mfString, cmdQuit, "退出 SaveHub LAN")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(a.hwnd)
	procTrackPopupMenu.Call(menu, tpmRightButton|tpmBottomAlign, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
}

func (a *App) handleCommand(id uintptr) {
	switch id {
	case cmdOpenWeb:
		if a.provider.LocalWebURL != nil {
			openInExplorer(a.provider.LocalWebURL())
		}
	case cmdCopyURL:
		if a.provider.LANWebURL != nil {
			url := a.provider.LANWebURL()
			if copyToClipboard(url) {
				a.NotifyBalloon("SaveHub LAN", "已复制局域网地址："+url, false)
			}
		}
	case cmdOpenVault:
		if a.provider.VaultDir != "" {
			_ = os.MkdirAll(a.provider.VaultDir, 0o755)
			openInExplorer(a.provider.VaultDir)
		}
	case cmdOpenLogs:
		if a.provider.LogDir != "" {
			_ = os.MkdirAll(a.provider.LogDir, 0o755)
			openInExplorer(a.provider.LogDir)
		}
	case cmdToggleSync:
		if a.provider.TogglePause != nil {
			a.provider.TogglePause()
			a.modifyIcon()
		}
	case cmdFirewall:
		if a.provider.OnConfigureFirewall != nil {
			go func() {
				if err := a.provider.OnConfigureFirewall(); err != nil {
					a.NotifyBalloon("SaveHub LAN 防火墙配置", err.Error(), true)
				} else {
					a.NotifyBalloon("SaveHub LAN", "已成功放行 Windows 局域网与 Tailscale 防火墙端口！", false)
				}
			}()
		}
	case cmdAutoStart:
		exePath, err := os.Executable()
		if err == nil {
			exePath, _ = filepath.Abs(exePath)
			next := !IsAutoStartEnabled()
			if err := SetAutoStart(next, exePath, a.provider.ConfigPath); err == nil {
				msg := "已开启 Windows 开机自动启动"
				if !next {
					msg = "已关闭 Windows 开机自动启动"
				}
				a.NotifyBalloon("SaveHub LAN", msg, false)
			}
		}
	case cmdQuit:
		if a.provider.OnQuit != nil {
			go a.provider.OnQuit()
		}
		procDestroyWindow.Call(a.hwnd)
	}
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeAppMu.RLock()
	app := activeApp
	activeAppMu.RUnlock()

	switch msg {
	case wmTrayIcon:
		if app != nil {
			switch lParam {
			case wmLButtonDbl:
				app.handleCommand(cmdOpenWeb)
			case wmRButtonUp, wmContextMenu:
				app.showPopupMenu()
			}
		}
		return 0
	case wmRefreshUI:
		if app != nil {
			app.modifyIcon()
		}
		return 0
	case wmCommand:
		if app != nil {
			app.handleCommand(wParam & 0xFFFF)
		}
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func createCircleIcon(fill, border color.RGBA) uintptr {
	const sz = 32
	img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
	cx, cy := float64(sz-1)/2.0, float64(sz-1)/2.0
	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			d2 := dx*dx + dy*dy
			switch {
			case d2 <= 11.5*11.5:
				// Subtle highlight dot at top-left for modern badge feel.
				if (dx+4)*(dx+4)+(dy+4)*(dy+4) <= 3.2*3.2 {
					img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 220})
				} else {
					img.SetNRGBA(x, y, color.NRGBA(fill))
				}
			case d2 <= 14.2*14.2:
				img.SetNRGBA(x, y, color.NRGBA(border))
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return 0
	}
	b := buf.Bytes()
	hIcon, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&b[0])),
		uintptr(len(b)),
		1,          // fIcon = TRUE
		0x00030000, // dwVer
		sz, sz, 0,
	)
	return hIcon
}

func copyUTF16(dst []uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	n := len(u)
	if n > len(dst) {
		n = len(dst)
		u[n-1] = 0
	}
	copy(dst[:n], u[:n])
}

func copyToClipboard(text string) bool {
	u, err := syscall.UTF16FromString(text)
	if err != nil {
		return false
	}
	sizeBytes := uintptr(len(u) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, sizeBytes)
	if hMem == 0 {
		return false
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return false
	}
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(u))
	copy(dst, u)
	procGlobalUnlock.Call(hMem)

	ok, _, _ := procOpenClipboard.Call(0)
	if ok == 0 {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	res, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem)
	return res != 0
}

func openInExplorer(target string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
}
