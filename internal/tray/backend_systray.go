//go:build linux || windows || (darwin && cgo)

package tray

import (
	"log/slog"

	"fyne.io/systray"
)

type systrayBackend struct{}

type systrayMenuItem struct {
	item *systray.MenuItem
}

// NewPlatformBackend returns the native system tray backend when available,
// or falls back to HeadlessBackend when headless is requested or no desktop
// session/D-Bus bus is reachable. The second return value is true when GUI mode is active.
func NewPlatformBackend(headless bool, logger *slog.Logger) (TrayBackend, bool) {
	if headless {
		return NewHeadlessBackend(), false
	}
	if logger == nil {
		logger = slog.Default()
	}
	if !canStartSystray(logger) {
		return NewHeadlessBackend(), false
	}
	return &systrayBackend{}, true
}

func (b *systrayBackend) Run(onReady, onExit func()) {
	systray.Run(onReady, onExit)
}

func (b *systrayBackend) Quit() {
	systray.Quit()
}

func (b *systrayBackend) SetIcon(data []byte) {
	systray.SetIcon(data)
}

func (b *systrayBackend) SetTitle(title string) {
	systray.SetTitle(title)
}

func (b *systrayBackend) SetTooltip(tooltip string) {
	systray.SetTooltip(tooltip)
}

func (b *systrayBackend) AddMenuItem(title, tooltip string) MenuItem {
	return &systrayMenuItem{item: systray.AddMenuItem(title, tooltip)}
}

func (b *systrayBackend) AddSeparator() {
	systray.AddSeparator()
}

func (m *systrayMenuItem) SetTitle(title string) {
	m.item.SetTitle(title)
}

func (m *systrayMenuItem) SetTooltip(tooltip string) {
	m.item.SetTooltip(tooltip)
}

func (m *systrayMenuItem) Enable() {
	m.item.Enable()
}

func (m *systrayMenuItem) Disable() {
	m.item.Disable()
}

func (m *systrayMenuItem) Show() {
	m.item.Show()
}

func (m *systrayMenuItem) Hide() {
	m.item.Hide()
}

func (m *systrayMenuItem) AddSubMenuItem(title, tooltip string) MenuItem {
	return &systrayMenuItem{item: m.item.AddSubMenuItem(title, tooltip)}
}

func (m *systrayMenuItem) Clicked() <-chan struct{} {
	return m.item.ClickedCh
}
