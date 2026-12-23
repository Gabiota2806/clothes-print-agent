package tray

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Gabiota2806/clothes-print-agent/internal/driver"
	"github.com/Gabiota2806/clothes-print-agent/internal/security"
)

type fakeMenuItem struct {
	mu       sync.Mutex
	title    string
	tooltip  string
	disabled bool
	hidden   bool
	children []*fakeMenuItem
	clickCh  chan struct{}
}

func newFakeMenuItem(title, tooltip string) *fakeMenuItem {
	return &fakeMenuItem{
		title:   title,
		tooltip: tooltip,
		clickCh: make(chan struct{}, 4),
	}
}

func (m *fakeMenuItem) SetTitle(title string) {
	m.mu.Lock()
	m.title = title
	m.mu.Unlock()
}

func (m *fakeMenuItem) Title() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.title
}

func (m *fakeMenuItem) SetTooltip(tooltip string) {
	m.mu.Lock()
	m.tooltip = tooltip
	m.mu.Unlock()
}

func (m *fakeMenuItem) Enable() {
	m.mu.Lock()
	m.disabled = false
	m.mu.Unlock()
}

func (m *fakeMenuItem) Disable() {
	m.mu.Lock()
	m.disabled = true
	m.mu.Unlock()
}

func (m *fakeMenuItem) Show() {
	m.mu.Lock()
	m.hidden = false
	m.mu.Unlock()
}

func (m *fakeMenuItem) Hide() {
	m.mu.Lock()
	m.hidden = true
	m.mu.Unlock()
}

func (m *fakeMenuItem) Hidden() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hidden
}

func (m *fakeMenuItem) AddSubMenuItem(title, tooltip string) MenuItem {
	child := newFakeMenuItem(title, tooltip)
	m.mu.Lock()
	m.children = append(m.children, child)
	m.mu.Unlock()
	return child
}

func (m *fakeMenuItem) Children() []*fakeMenuItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*fakeMenuItem, len(m.children))
	copy(out, m.children)
	return out
}

func (m *fakeMenuItem) Clicked() <-chan struct{} {
	return m.clickCh
}

func (m *fakeMenuItem) Click() {
	m.clickCh <- struct{}{}
}

type fakeTrayBackend struct {
	mu       sync.Mutex
	icon     []byte
	title    string
	tooltip  string
	items    []*fakeMenuItem
	quitOnce sync.Once
	quitCh   chan struct{}
	readyCh  chan struct{}
}

func newFakeTrayBackend() *fakeTrayBackend {
	return &fakeTrayBackend{
		quitCh:  make(chan struct{}),
		readyCh: make(chan struct{}),
	}
}

func (b *fakeTrayBackend) Run(onReady, onExit func()) {
	onReady()
	close(b.readyCh)
	<-b.quitCh
	onExit()
}

func (b *fakeTrayBackend) Quit() {
	b.quitOnce.Do(func() {
		close(b.quitCh)
	})
}

func (b *fakeTrayBackend) SetIcon(data []byte) {
	b.mu.Lock()
	b.icon = data
	b.mu.Unlock()
}

func (b *fakeTrayBackend) SetTitle(title string) {
	b.mu.Lock()
	b.title = title
	b.mu.Unlock()
}

func (b *fakeTrayBackend) SetTooltip(tooltip string) {
	b.mu.Lock()
	b.tooltip = tooltip
	b.mu.Unlock()
}

func (b *fakeTrayBackend) AddMenuItem(title, tooltip string) MenuItem {
	item := newFakeMenuItem(title, tooltip)
	b.mu.Lock()
	b.items = append(b.items, item)
	b.mu.Unlock()
	return item
}

func (b *fakeTrayBackend) AddSeparator() {}

func (b *fakeTrayBackend) Item(index int) *fakeMenuItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.items[index]
}

type fakeClipboard struct {
	mu      sync.Mutex
	written []string
	err     error
}

func (c *fakeClipboard) WriteText(_ context.Context, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.written = append(c.written, text)
	return nil
}

func (c *fakeClipboard) Last() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.written) == 0 {
		return ""
	}
	return c.written[len(c.written)-1]
}

type fakePrinterLister struct {
	mu       sync.Mutex
	printers []driver.PrinterInfo
	err      error
}

func (l *fakePrinterLister) ListPrinters(_ context.Context) ([]driver.PrinterInfo, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return nil, l.err
	}
	out := make([]driver.PrinterInfo, len(l.printers))
	copy(out, l.printers)
	return out, nil
}

func (l *fakePrinterLister) Set(printers []driver.PrinterInfo, err error) {
	l.mu.Lock()
	l.printers = printers
	l.err = err
	l.mu.Unlock()
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", msg)
}

func startTestController(t *testing.T, clock *fakeClock, lister *fakePrinterLister, clip *fakeClipboard) (
	*fakeTrayBackend, *security.PairingManager, <-chan error, context.CancelFunc, *sync.WaitGroup, *int,
) {
	t.Helper()
	tokensFile := filepath.Join(t.TempDir(), "tokens.json")
	pairing, err := security.NewPairingManager(security.PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	backend := newFakeTrayBackend()
	var quitCalls int
	var quitMu sync.Mutex
	ctrl := NewController(ControllerOptions{
		Backend:              backend,
		Pairing:              pairing,
		Driver:               lister,
		Clipboard:            clip,
		ListenAddr:           "127.0.0.1:19191",
		Version:              "1.0.0",
		RefreshInterval:      25 * time.Millisecond,
		CopyFeedbackDuration: 60 * time.Millisecond,
		Clock:                clock.Now,
		OnQuit: func() {
			quitMu.Lock()
			quitCalls++
			quitMu.Unlock()
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		doneCh <- ctrl.Run(ctx)
	}()

	<-backend.readyCh
	return backend, pairing, doneCh, cancel, &wg, &quitCalls
}

func TestTrayInitialRenderAndObserverUpdate(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
	lister := &fakePrinterLister{
		printers: []driver.PrinterInfo{
			{Name: "POS-58", IsDefault: true, Status: "idle"},
			{Name: "XP-365B", IsDefault: false, Status: "printing"},
		},
	}
	clip := &fakeClipboard{}

	backend, pairing, doneCh, cancel, wg, _ := startTestController(t, clock, lister, clip)
	defer func() {
		cancel()
		wg.Wait()
	}()

	initialCode, _ := pairing.ActiveCode()
	if got := backend.Item(0).Title(); got != "Clothes Print Agent v1.0.0" {
		t.Fatalf("header = %q", got)
	}
	if got := backend.Item(1).Title(); got != "Estado: Activo (127.0.0.1:19191) | Vinculados: 0" {
		t.Fatalf("status = %q", got)
	}
	if got := backend.Item(2).Title(); got != fmt.Sprintf("Copiar código: %s", initialCode) {
		t.Fatalf("copyItem = %q", got)
	}

	// Wait for initial async printer refresh.
	parent := backend.Item(4)
	waitUntil(t, time.Second, func() bool {
		return parent.Title() == "Impresoras detectadas (2)"
	}, "initial printer submenu refresh")

	slots := parent.Children()
	if slots[0].Title() != "POS-58 (Predeterminada) [idle]" || slots[0].Hidden() {
		t.Fatalf("slot[0] = %q hidden=%v", slots[0].Title(), slots[0].Hidden())
	}
	if slots[1].Title() != "XP-365B [printing]" || slots[1].Hidden() {
		t.Fatalf("slot[1] = %q hidden=%v", slots[1].Title(), slots[1].Hidden())
	}
	if !slots[2].Hidden() {
		t.Fatalf("expected unused slot[2] to be hidden")
	}

	// External pairing must notify controller via observer hook.
	if _, err := pairing.Pair(initialCode, "Caja 1", "http://localhost"); err != nil {
		t.Fatalf("Pair failed: %v", err)
	}
	newCode, _ := pairing.ActiveCode()
	waitUntil(t, time.Second, func() bool {
		return strings.Contains(backend.Item(1).Title(), "Vinculados: 1") &&
			backend.Item(2).Title() == fmt.Sprintf("Copiar código: %s", newCode)
	}, "observer update after pairing")

	// Regenerate button rotates code.
	backend.Item(3).Click()
	waitUntil(t, time.Second, func() bool {
		cur, _ := pairing.ActiveCode()
		return cur != newCode && backend.Item(2).Title() == fmt.Sprintf("Copiar código: %s", cur)
	}, "code rotation from tray button")

	// Quit button exits cleanly.
	backend.Item(6).Click()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Run to exit after Quit click")
	}
}

func TestTrayCopyCodeValidAndAutoRenewAndClipboardFailure(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
	lister := &fakePrinterLister{}
	clip := &fakeClipboard{}

	backend, pairing, _, cancel, wg, _ := startTestController(t, clock, lister, clip)
	defer func() {
		cancel()
		wg.Wait()
	}()

	// Copy while code is valid.
	code1, _ := pairing.ActiveCode()
	copyItem := backend.Item(2)
	copyItem.Click()
	waitUntil(t, time.Second, func() bool {
		return clip.Last() == code1 && copyItem.Title() == fmt.Sprintf("Copiado: %s", code1)
	}, "valid code copy feedback")
	waitUntil(t, time.Second, func() bool {
		return copyItem.Title() == fmt.Sprintf("Copiar código: %s", code1)
	}, "copy title restore after feedback duration")

	// Advance so less than CodeAutoRenewMargin remains, then click Copy.
	clock.Advance(5*time.Minute - 10*time.Second)
	copyItem.Click()
	waitUntil(t, time.Second, func() bool {
		cur, _ := pairing.ActiveCode()
		return cur != code1 && clip.Last() == cur && copyItem.Title() == fmt.Sprintf("Copiado: %s", cur)
	}, "auto-renewed code copied when near expiry")

	// Simulate clipboard failure.
	clip.mu.Lock()
	clip.err = errors.New("no clipboard")
	clip.mu.Unlock()
	code2, _ := pairing.ActiveCode()
	copyItem.Click()
	waitUntil(t, time.Second, func() bool {
		return copyItem.Title() == fmt.Sprintf("Sin portapapeles — Código: %s", code2)
	}, "fallback label when clipboard fails")
	waitUntil(t, time.Second, func() bool {
		return copyItem.Title() == fmt.Sprintf("Copiar código: %s", code2)
	}, "restore after clipboard error feedback")
}

func TestTrayPrinterRefreshTruncationShrinkAndError(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
	many := make([]driver.PrinterInfo, 23)
	for i := range many {
		many[i] = driver.PrinterInfo{Name: fmt.Sprintf("PRN-%02d", i+1), Status: "idle"}
	}
	lister := &fakePrinterLister{printers: many}
	clip := &fakeClipboard{}

	backend, _, _, cancel, wg, _ := startTestController(t, clock, lister, clip)
	defer func() {
		cancel()
		wg.Wait()
	}()

	parent := backend.Item(4)
	refreshBtn := backend.Item(5)
	waitUntil(t, time.Second, func() bool {
		return parent.Title() == "Impresoras detectadas (20+)"
	}, "truncated printer count")

	slots := parent.Children()
	if got := slots[MaxPrinterMenuSlots-1].Title(); got != "... y 4 más" {
		t.Fatalf("last slot = %q, want %q", got, "... y 4 más")
	}

	// Shrink to 0 printers and refresh.
	lister.Set([]driver.PrinterInfo{}, nil)
	refreshBtn.Click()
	waitUntil(t, time.Second, func() bool {
		return parent.Title() == "Impresoras detectadas (0)"
	}, "empty printer refresh")
	if slots[0].Title() != "Sin impresoras detectadas" || slots[0].Hidden() {
		t.Fatalf("slot[0] = %q hidden=%v", slots[0].Title(), slots[0].Hidden())
	}
	if !slots[1].Hidden() {
		t.Fatal("expected slot[1] to be hidden after shrink")
	}

	// Driver error and refresh.
	lister.Set(nil, errors.New("cups down"))
	refreshBtn.Click()
	waitUntil(t, time.Second, func() bool {
		return parent.Title() == "Impresoras (error al consultar)"
	}, "driver error state")
	if slots[0].Title() != "Error al consultar impresoras" {
		t.Fatalf("slot[0] = %q", slots[0].Title())
	}
}
