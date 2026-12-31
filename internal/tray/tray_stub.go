//go:build !windows

package tray

// StateProvider mirrors the Windows tray state provider on non-Windows builds.
type StateProvider struct {
	LocalWebURL   func() string
	LANWebURL     func() string
	DeckSummary   func() string
	PCSummary     func() string
	ConflictCount func() int
	CanPauseSync  func() bool
	IsSyncPaused  func() bool
	TogglePause   func()
	VaultDir            string
	LogDir              string
	ConfigPath          string
	OnConfigureFirewall func() error
	OnQuit              func()
}

// App is a no-op tray stub on non-Windows OSes.
type App struct{}

func New(provider StateProvider) *App { return &App{} }
func (a *App) Run() error             { return nil }
func (a *App) Refresh()               {}
func (a *App) NotifyBalloon(title, message string, warning bool) {
}
func (a *App) Stop() {}

func IsAutoStartEnabled() bool                { return false }
func SetAutoStart(bool, string, string) error { return nil }
