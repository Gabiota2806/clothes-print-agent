package tray

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Gabiota2806/clothes-print-agent/internal/driver"
)

const (
	// MaxPrinterMenuSlots caps pre-allocated submenu entries to avoid leaking
	// D-Bus/Win32 menu handles across repeated refreshes.
	MaxPrinterMenuSlots = 20
	// CodeAutoRenewMargin refreshes codes nearing expiry before copying them.
	CodeAutoRenewMargin = 30 * time.Second
	// DefaultCopyFeedbackDuration controls how long temporary copy confirmation text stays visible.
	DefaultCopyFeedbackDuration = 2500 * time.Millisecond
	// DefaultRefreshInterval controls periodic expiry and paired-count checks.
	DefaultRefreshInterval = 15 * time.Second
	// printerQueryTimeout bounds driver discovery calls triggered from the tray menu.
	printerQueryTimeout = 10 * time.Second
)

// MenuItem abstracts a native system tray menu entry.
type MenuItem interface {
	SetTitle(title string)
	SetTooltip(tooltip string)
	Enable()
	Disable()
	Show()
	Hide()
	AddSubMenuItem(title, tooltip string) MenuItem
	Clicked() <-chan struct{}
}

// TrayBackend abstracts the OS-specific system tray implementation.
type TrayBackend interface {
	Run(onReady, onExit func())
	Quit()
	SetIcon(data []byte)
	SetTitle(title string)
	SetTooltip(tooltip string)
	AddMenuItem(title, tooltip string) MenuItem
	AddSeparator()
}

// PairingSource exposes pairing state and change notifications to the tray controller.
type PairingSource interface {
	ActiveCode() (string, time.Time)
	RegenerateCode() (string, time.Time, error)
	PairedCount() int
	SetOnChange(fn func())
}

// PrinterLister abstracts printer discovery for the tray submenu.
type PrinterLister interface {
	ListPrinters(ctx context.Context) ([]driver.PrinterInfo, error)
}

// ControllerOptions configures a tray Controller.
type ControllerOptions struct {
	Backend              TrayBackend
	Pairing              PairingSource
	Driver               PrinterLister
	Clipboard            Clipboard
	ListenAddr           string
	Version              string
	RefreshInterval      time.Duration
	CopyFeedbackDuration time.Duration
	Clock                func() time.Time
	Logger               *slog.Logger
	OnQuit               func()
}

// Controller manages the system tray lifecycle, menu state, and user interactions.
type Controller struct {
	backend              TrayBackend
	pairing              PairingSource
	driver               PrinterLister
	clipboard            Clipboard
	listenAddr           string
	version              string
	refreshInterval      time.Duration
	copyFeedbackDuration time.Duration
	clock                func() time.Time
	logger               *slog.Logger
	onQuit               func()

	quitOnce sync.Once
	stopOnce sync.Once
	stopCh   chan struct{}

	statusItem          MenuItem
	copyItem            MenuItem
	regenItem           MenuItem
	printersParentItem  MenuItem
	printerSlots        []MenuItem
	refreshPrintersItem MenuItem
	quitItem            MenuItem

	feedbackActive bool
	feedbackText   string
}

// NewController constructs a tray Controller with sensible defaults.
func NewController(opts ControllerOptions) *Controller {
	backend := opts.Backend
	if backend == nil {
		backend = NewHeadlessBackend()
	}
	clipboard := opts.Clipboard
	if clipboard == nil {
		clipboard = NewClipboard()
	}
	refreshInterval := opts.RefreshInterval
	if refreshInterval <= 0 {
		refreshInterval = DefaultRefreshInterval
	}
	feedbackDuration := opts.CopyFeedbackDuration
	if feedbackDuration <= 0 {
		feedbackDuration = DefaultCopyFeedbackDuration
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &Controller{
		backend:              backend,
		pairing:              opts.Pairing,
		driver:               opts.Driver,
		clipboard:            clipboard,
		listenAddr:           opts.ListenAddr,
		version:              opts.Version,
		refreshInterval:      refreshInterval,
		copyFeedbackDuration: feedbackDuration,
		clock:                clock,
		logger:               logger,
		onQuit:               opts.OnQuit,
		stopCh:               make(chan struct{}),
	}
}

// Run starts the tray backend loop and blocks until Quit is requested or ctx is canceled.
func (c *Controller) Run(ctx context.Context) error {
	loopDone := make(chan struct{})
	watchDone := make(chan struct{})
	var watchStop sync.Once
	stopWatch := make(chan struct{})

	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			c.backend.Quit()
		case <-stopWatch:
		}
	}()

	pairingChangedCh := make(chan struct{}, 1)
	printersRefreshCh := make(chan printersSnapshot, 1)

	onReady := func() {
		c.backend.SetIcon(appIcon)
		c.backend.SetTooltip(fmt.Sprintf("Clothes Print Agent — %s", c.listenAddr))
		c.buildMenu()

		if c.pairing != nil {
			c.pairing.SetOnChange(func() {
				select {
				case pairingChangedCh <- struct{}{}:
				default:
				}
			})
		}

		c.updateStatusAndCode(false)
		c.startPrinterRefresh(ctx, printersRefreshCh)

		go func() {
			defer close(loopDone)
			c.eventLoop(ctx, pairingChangedCh, printersRefreshCh)
		}()
	}

	onExit := func() {
		if c.pairing != nil {
			c.pairing.SetOnChange(nil)
		}
		c.stopOnce.Do(func() {
			close(c.stopCh)
		})
		watchStop.Do(func() {
			close(stopWatch)
		})
		select {
		case <-loopDone:
		case <-time.After(2 * time.Second):
		}
		c.invokeOnQuit()
	}

	c.backend.Run(onReady, onExit)

	watchStop.Do(func() {
		close(stopWatch)
	})
	<-watchDone
	return nil
}

func (c *Controller) buildMenu() {
	header := c.backend.AddMenuItem(fmt.Sprintf("Clothes Print Agent v%s", c.version), "Agente local de impresión térmica")
	header.Disable()

	c.statusItem = c.backend.AddMenuItem(
		fmt.Sprintf("Estado: Activo (%s) | Vinculados: 0", c.listenAddr),
		"Estado del servidor HTTP local",
	)
	c.statusItem.Disable()

	c.backend.AddSeparator()

	c.copyItem = c.backend.AddMenuItem(
		"Copiar código: ------",
		"Copia el código de vinculación de 6 dígitos al portapapeles",
	)
	c.regenItem = c.backend.AddMenuItem(
		"Generar nuevo código",
		"Genera un código de vinculación nuevo de 6 dígitos",
	)

	c.backend.AddSeparator()

	c.printersParentItem = c.backend.AddMenuItem(
		"Impresoras detectadas (0)",
		"Listado rápido de impresoras disponibles en el sistema",
	)
	c.printerSlots = make([]MenuItem, MaxPrinterMenuSlots)
	for i := range c.printerSlots {
		slot := c.printersParentItem.AddSubMenuItem("", "")
		slot.Disable()
		if i == 0 {
			slot.SetTitle("Sin impresoras detectadas")
			slot.Show()
		} else {
			slot.Hide()
		}
		c.printerSlots[i] = slot
	}

	c.refreshPrintersItem = c.backend.AddMenuItem(
		"Actualizar impresoras",
		"Vuelve a consultar las impresoras instaladas en el sistema",
	)

	c.backend.AddSeparator()

	c.quitItem = c.backend.AddMenuItem(
		"Salir",
		"Detiene el agente local de impresión",
	)
}

type printersSnapshot struct {
	printers []driver.PrinterInfo
	err      error
}

func (c *Controller) eventLoop(ctx context.Context, pairingChangedCh <-chan struct{}, printersRefreshCh chan printersSnapshot) {
	ticker := time.NewTicker(c.refreshInterval)
	defer ticker.Stop()

	var feedbackTimer *time.Timer
	var feedbackCh <-chan time.Time

	resetFeedbackTimer := func() {
		if feedbackTimer == nil {
			feedbackTimer = time.NewTimer(c.copyFeedbackDuration)
			feedbackCh = feedbackTimer.C
			return
		}
		if !feedbackTimer.Stop() {
			select {
			case <-feedbackTimer.C:
			default:
			}
		}
		feedbackTimer.Reset(c.copyFeedbackDuration)
		feedbackCh = feedbackTimer.C
	}

	clearFeedback := func() {
		if feedbackTimer != nil {
			if !feedbackTimer.Stop() {
				select {
				case <-feedbackTimer.C:
				default:
				}
			}
		}
		feedbackCh = nil
		c.feedbackActive = false
		c.feedbackText = ""
	}

	defer func() {
		if feedbackTimer != nil {
			feedbackTimer.Stop()
		}
	}()

	for {
		select {
		case <-c.stopCh:
			return

		case <-c.copyItem.Clicked():
			text := c.handleCopyCode(ctx)
			c.feedbackActive = true
			c.feedbackText = text
			c.copyItem.SetTitle(text)
			c.updateStatusOnly()
			resetFeedbackTimer()

		case <-c.regenItem.Clicked():
			if c.pairing != nil {
				if _, _, err := c.pairing.RegenerateCode(); err != nil {
					c.logger.Error("failed to regenerate pairing code from tray", "error", err)
				}
			}
			clearFeedback()
			c.updateStatusAndCode(false)

		case <-c.refreshPrintersItem.Clicked():
			c.startPrinterRefresh(ctx, printersRefreshCh)

		case <-c.quitItem.Clicked():
			c.invokeOnQuit()
			c.backend.Quit()
			return

		case <-pairingChangedCh:
			c.updateStatusAndCode(false)

		case snap := <-printersRefreshCh:
			c.applyPrintersSnapshot(snap)

		case <-ticker.C:
			c.updateStatusAndCode(true)

		case <-feedbackCh:
			clearFeedback()
			c.updateStatusAndCode(false)
		}
	}
}

func (c *Controller) handleCopyCode(ctx context.Context) string {
	if c.pairing == nil {
		return "Código no disponible"
	}

	code, expiresAt := c.pairing.ActiveCode()
	now := c.clock()
	if code == "" || !expiresAt.After(now.Add(CodeAutoRenewMargin)) {
		newCode, _, err := c.pairing.RegenerateCode()
		if err != nil {
			c.logger.Error("failed to auto-renew pairing code before copy", "error", err)
			if code == "" {
				return "Error al generar código"
			}
		} else {
			code = newCode
			c.logger.Info("pairing code auto-renewed from tray")
		}
	}

	if err := c.clipboard.WriteText(ctx, code); err != nil {
		c.logger.Warn("clipboard write failed; code remains visible in tray menu", "error", err)
		return fmt.Sprintf("Sin portapapeles — Código: %s", code)
	}
	return fmt.Sprintf("Copiado: %s", code)
}

func (c *Controller) updateStatusOnly() {
	paired := 0
	if c.pairing != nil {
		paired = c.pairing.PairedCount()
	}
	if c.statusItem != nil {
		c.statusItem.SetTitle(fmt.Sprintf("Estado: Activo (%s) | Vinculados: %d", c.listenAddr, paired))
	}
}

func (c *Controller) updateStatusAndCode(renewIfExpired bool) {
	if c.pairing == nil {
		return
	}

	code, expiresAt := c.pairing.ActiveCode()
	if renewIfExpired && (code == "" || !expiresAt.After(c.clock())) {
		newCode, _, err := c.pairing.RegenerateCode()
		if err != nil {
			c.logger.Error("failed to auto-renew expired pairing code", "error", err)
		} else {
			code = newCode
			c.logger.Info("expired pairing code auto-renewed")
		}
	}

	c.updateStatusOnly()
	if c.copyItem != nil && !c.feedbackActive {
		if code == "" {
			c.copyItem.SetTitle("Copiar código: ------")
		} else {
			c.copyItem.SetTitle(fmt.Sprintf("Copiar código: %s", code))
		}
	}
}

func (c *Controller) startPrinterRefresh(ctx context.Context, out chan printersSnapshot) {
	if c.driver == nil {
		return
	}
	go func() {
		qctx, cancel := context.WithTimeout(ctx, printerQueryTimeout)
		defer cancel()
		printers, err := c.driver.ListPrinters(qctx)
		snap := printersSnapshot{printers: printers, err: err}
		select {
		case out <- snap:
		default:
			select {
			case <-out:
			default:
			}
			select {
			case out <- snap:
			default:
			}
		}
	}()
}

func (c *Controller) applyPrintersSnapshot(snap printersSnapshot) {
	if c.printersParentItem == nil || len(c.printerSlots) == 0 {
		return
	}

	if snap.err != nil {
		c.logger.Warn("failed to refresh printers for tray menu", "error", snap.err)
		c.printersParentItem.SetTitle("Impresoras (error al consultar)")
		c.printerSlots[0].SetTitle("Error al consultar impresoras")
		c.printerSlots[0].Show()
		for i := 1; i < len(c.printerSlots); i++ {
			c.printerSlots[i].Hide()
		}
		return
	}

	total := len(snap.printers)
	if total == 0 {
		c.printersParentItem.SetTitle("Impresoras detectadas (0)")
		c.printerSlots[0].SetTitle("Sin impresoras detectadas")
		c.printerSlots[0].Show()
		for i := 1; i < len(c.printerSlots); i++ {
			c.printerSlots[i].Hide()
		}
		return
	}

	if total > len(c.printerSlots) {
		c.printersParentItem.SetTitle(fmt.Sprintf("Impresoras detectadas (%d+)", len(c.printerSlots)))
		displayCount := len(c.printerSlots) - 1
		for i := 0; i < displayCount; i++ {
			c.printerSlots[i].SetTitle(formatPrinterLabel(snap.printers[i]))
			c.printerSlots[i].Show()
		}
		remaining := total - displayCount
		c.printerSlots[displayCount].SetTitle(fmt.Sprintf("... y %d más", remaining))
		c.printerSlots[displayCount].Show()
		return
	}

	c.printersParentItem.SetTitle(fmt.Sprintf("Impresoras detectadas (%d)", total))
	for i := 0; i < total; i++ {
		c.printerSlots[i].SetTitle(formatPrinterLabel(snap.printers[i]))
		c.printerSlots[i].Show()
	}
	for i := total; i < len(c.printerSlots); i++ {
		c.printerSlots[i].Hide()
	}
}

func formatPrinterLabel(p driver.PrinterInfo) string {
	status := p.Status
	if status == "" {
		status = "unknown"
	}
	if p.IsDefault {
		return fmt.Sprintf("%s (Predeterminada) [%s]", p.Name, status)
	}
	return fmt.Sprintf("%s [%s]", p.Name, status)
}

func (c *Controller) invokeOnQuit() {
	c.quitOnce.Do(func() {
		if c.onQuit != nil {
			c.onQuit()
		}
	})
}
