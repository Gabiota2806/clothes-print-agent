package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strings"

	"github.com/Gabiota2806/clothes-print-agent/internal/config"
	"github.com/Gabiota2806/clothes-print-agent/internal/driver"
	"github.com/Gabiota2806/clothes-print-agent/internal/jobs"
	"github.com/Gabiota2806/clothes-print-agent/internal/security"
)

const (
	defaultTokenLabel = "Browser"
	maxLabelRunes     = 100
)

// Dependencies groups the collaborators required to build the HTTP handler.
type Dependencies struct {
	Driver        driver.PrinterDriver
	Pairing       *security.PairingManager
	Deduplicator  *jobs.Deduplicator
	OriginMatcher *security.OriginMatcher
	Version       string
	Logger        *slog.Logger
}

type handler struct {
	deps Dependencies
}

type errorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

type healthResponse struct {
	OK            bool   `json:"ok"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	Version       string `json:"version"`
	PairedCount   int    `json:"paired_count"`
	Authenticated bool   `json:"authenticated"`
}

type pairRequest struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

type pairResponse struct {
	Token string `json:"token"`
	Label string `json:"label"`
}

type printersResponse struct {
	Printers []driver.PrinterInfo `json:"printers"`
}

type printRequest struct {
	JobID         string           `json:"job_id"`
	PrinterName   string           `json:"printer_name"`
	Format        string           `json:"format"`
	ContentBase64 string           `json:"content_base64"`
	Copies        int              `json:"copies"`
	Paper         driver.PaperSize `json:"paper"`
}

type printResponse struct {
	Printed      bool   `json:"printed"`
	JobID        string `json:"job_id"`
	Deduplicated bool   `json:"deduplicated"`
}

type drawerOpenRequest struct {
	PrinterName string `json:"printer_name"`
	Pin         *int   `json:"pin"`
	OnTime      *int   `json:"on_time"`
	OffTime     *int   `json:"off_time"`
	JobID       string `json:"job_id"`
}

type drawerOpenResponse struct {
	Opened       bool `json:"opened"`
	Deduplicated bool `json:"deduplicated"`
}

// NewHandler constructs the agent HTTP handler with CORS/PNA middleware applied
// to the entire mux so preflight OPTIONS requests and origin checks run before routing.
func NewHandler(deps Dependencies) http.Handler {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.Version == "" {
		deps.Version = config.Version
	}

	h := &handler{deps: deps}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", h.handleHealth)
	mux.HandleFunc("POST /v1/pair", h.handlePair)
	mux.Handle("GET /v1/printers", h.requireAuth(http.HandlerFunc(h.handleListPrinters)))
	mux.Handle("POST /v1/print", h.requireAuth(http.HandlerFunc(h.handlePrint)))
	mux.Handle("POST /v1/drawer/open", h.requireAuth(http.HandlerFunc(h.handleDrawerOpen)))

	return security.CORSPNAMiddleware(deps.OriginMatcher)(mux)
}

func (h *handler) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Agent-Token")
		if !h.deps.Pairing.ValidateToken(token) {
			writeError(w, http.StatusUnauthorized, "invalid_token", "invalid or missing agent token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	authenticated := h.deps.Pairing.ValidateToken(r.Header.Get("X-Agent-Token"))
	writeJSON(w, http.StatusOK, healthResponse{
		OK:            true,
		OS:            h.deps.Driver.DetectOS(),
		Arch:          runtime.GOARCH,
		Version:       h.deps.Version,
		PairedCount:   h.deps.Pairing.PairedCount(),
		Authenticated: authenticated,
	})
}

func (h *handler) handlePair(w http.ResponseWriter, r *http.Request) {
	var req pairRequest
	if !decodeJSON(w, r, config.MaxSmallBodyBytes, &req) {
		return
	}

	if !isSixASCIIDigits(req.Code) {
		writeError(w, http.StatusBadRequest, "invalid_request", "code must be exactly 6 ASCII digits")
		return
	}

	rawToken, err := h.deps.Pairing.Pair(req.Code, req.Label, r.Header.Get("Origin"))
	if err != nil {
		switch {
		case errors.Is(err, security.ErrExpiredCode):
			writeError(w, http.StatusUnauthorized, "expired_code", "pairing code has expired")
		case errors.Is(err, security.ErrTooManyAttempts):
			writeError(w, http.StatusUnauthorized, "too_many_attempts", "too many failed pairing attempts")
		case errors.Is(err, security.ErrInvalidCode):
			writeError(w, http.StatusUnauthorized, "invalid_code", "invalid pairing code")
		default:
			h.deps.Logger.ErrorContext(r.Context(), "pairing failed", "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to pair client")
		}
		return
	}

	writeJSON(w, http.StatusOK, pairResponse{
		Token: rawToken,
		Label: normalizeLabel(req.Label),
	})
}

func (h *handler) handleListPrinters(w http.ResponseWriter, r *http.Request) {
	printers, err := h.deps.Driver.ListPrinters(r.Context())
	if err != nil {
		h.deps.Logger.ErrorContext(r.Context(), "failed to list printers", "error", err)
		writeError(w, http.StatusInternalServerError, "driver_error", "failed to list printers")
		return
	}
	if printers == nil {
		printers = []driver.PrinterInfo{}
	}
	writeJSON(w, http.StatusOK, printersResponse{Printers: printers})
}

func (h *handler) handlePrint(w http.ResponseWriter, r *http.Request) {
	var req printRequest
	if !decodeJSON(w, r, config.MaxPrintBodyBytes, &req) {
		return
	}

	jobID := strings.TrimSpace(req.JobID)
	printerName := strings.TrimSpace(req.PrinterName)
	if jobID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "job_id is required")
		return
	}
	if printerName == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "printer_name is required")
		return
	}
	if req.Format != "raw" && req.Format != "pdf" {
		writeError(w, http.StatusBadRequest, "invalid_request", "format must be \"raw\" or \"pdf\"")
		return
	}
	if req.ContentBase64 == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "content_base64 is required")
		return
	}

	copies := req.Copies
	if copies == 0 {
		copies = 1
	}
	if copies < 0 || copies > config.MaxCopies {
		writeError(w, http.StatusBadRequest, "invalid_request", "copies must be between 1 and 60")
		return
	}

	decoded, err := base64.StdEncoding.DecodeString(req.ContentBase64)
	if err != nil || len(decoded) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "content_base64 must be valid non-empty base64")
		return
	}

	if req.Format == "pdf" && (req.Paper.WidthMM < 0 || req.Paper.HeightMM < 0) {
		writeError(w, http.StatusBadRequest, "invalid_request", "paper dimensions must be non-negative")
		return
	}

	if h.deps.Deduplicator.Acquire(jobID) {
		writeJSON(w, http.StatusOK, printResponse{
			Printed:      true,
			JobID:        jobID,
			Deduplicated: true,
		})
		return
	}

	if req.Format == "raw" {
		err = h.deps.Driver.PrintRaw(r.Context(), printerName, decoded, copies)
	} else {
		err = h.deps.Driver.PrintPdf(r.Context(), printerName, decoded, req.Paper, copies)
	}
	if err != nil {
		h.deps.Deduplicator.Release(jobID)
		h.writeDriverError(w, r, "print job failed", err)
		return
	}

	h.deps.Deduplicator.Complete(jobID)
	writeJSON(w, http.StatusOK, printResponse{
		Printed:      true,
		JobID:        jobID,
		Deduplicated: false,
	})
}

func (h *handler) handleDrawerOpen(w http.ResponseWriter, r *http.Request) {
	var req drawerOpenRequest
	if !decodeJSON(w, r, config.MaxSmallBodyBytes, &req) {
		return
	}

	printerName := strings.TrimSpace(req.PrinterName)
	if printerName == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "printer_name is required")
		return
	}

	pin := 0
	if req.Pin != nil {
		pin = *req.Pin
	}
	if pin != 0 && pin != 1 {
		writeError(w, http.StatusBadRequest, "invalid_request", "pin must be 0 or 1")
		return
	}

	onTime := 25
	if req.OnTime != nil {
		onTime = *req.OnTime
	}
	if onTime < 1 || onTime > 255 {
		writeError(w, http.StatusBadRequest, "invalid_request", "on_time must be between 1 and 255")
		return
	}

	offTime := 250
	if req.OffTime != nil {
		offTime = *req.OffTime
	}
	if offTime < 1 || offTime > 255 {
		writeError(w, http.StatusBadRequest, "invalid_request", "off_time must be between 1 and 255")
		return
	}

	jobID := strings.TrimSpace(req.JobID)
	dedupKey := ""
	if jobID != "" {
		dedupKey = "drawer:" + jobID
		if h.deps.Deduplicator.Acquire(dedupKey) {
			writeJSON(w, http.StatusOK, drawerOpenResponse{
				Opened:       true,
				Deduplicated: true,
			})
			return
		}
	}

	pulse := []byte{0x1B, 0x70, byte(pin), byte(onTime), byte(offTime)}
	if err := h.deps.Driver.PrintRaw(r.Context(), printerName, pulse, 1); err != nil {
		if dedupKey != "" {
			h.deps.Deduplicator.Release(dedupKey)
		}
		h.writeDriverError(w, r, "drawer open failed", err)
		return
	}

	if dedupKey != "" {
		h.deps.Deduplicator.Complete(dedupKey)
	}
	writeJSON(w, http.StatusOK, drawerOpenResponse{
		Opened:       true,
		Deduplicated: false,
	})
}

func (h *handler) writeDriverError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	switch {
	case errors.Is(err, driver.ErrPrinterNotFound):
		writeError(w, http.StatusNotFound, "printer_not_found", "printer not found")
	case errors.Is(err, driver.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid print job input")
	default:
		h.deps.Logger.ErrorContext(r.Context(), msg, "error", err)
		writeError(w, http.StatusInternalServerError, "driver_error", "printer driver error")
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "request body is required")
		return false
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)

	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON payload")
		return false
	}

	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "unexpected trailing data in JSON payload")
		return false
	}

	return true
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{
		Error: message,
		Code:  code,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func isSixASCIIDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func normalizeLabel(label string) string {
	trimmed := strings.TrimSpace(label)
	if trimmed == "" {
		return defaultTokenLabel
	}
	runes := []rune(trimmed)
	if len(runes) > maxLabelRunes {
		return string(runes[:maxLabelRunes])
	}
	return trimmed
}
