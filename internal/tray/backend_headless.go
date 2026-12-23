package tray

import "sync"

// HeadlessBackend is a no-op TrayBackend used with --headless, on environments
// without a graphical session, and in automated tests.
type HeadlessBackend struct {
	quitOnce sync.Once
	quitCh   chan struct{}
}

// NewHeadlessBackend constructs a HeadlessBackend.
func NewHeadlessBackend() *HeadlessBackend {
	return &HeadlessBackend{
		quitCh: make(chan struct{}),
	}
}

func (b *HeadlessBackend) Run(onReady, onExit func()) {
	if onReady != nil {
		onReady()
	}
	<-b.quitCh
	if onExit != nil {
		onExit()
	}
}

func (b *HeadlessBackend) Quit() {
	b.quitOnce.Do(func() {
		close(b.quitCh)
	})
}

func (*HeadlessBackend) SetIcon(_ []byte) {}

func (*HeadlessBackend) SetTitle(_ string) {}

func (*HeadlessBackend) SetTooltip(_ string) {}

func (*HeadlessBackend) AddMenuItem(_, _ string) MenuItem {
	return noopMenuItem{}
}

func (*HeadlessBackend) AddSeparator() {}

type noopMenuItem struct{}

func (noopMenuItem) SetTitle(_ string)                   {}
func (noopMenuItem) SetTooltip(_ string)                 {}
func (noopMenuItem) Enable()                             {}
func (noopMenuItem) Disable()                            {}
func (noopMenuItem) Show()                               {}
func (noopMenuItem) Hide()                               {}
func (noopMenuItem) AddSubMenuItem(_, _ string) MenuItem { return noopMenuItem{} }
func (noopMenuItem) Clicked() <-chan struct{}            { return nil }
