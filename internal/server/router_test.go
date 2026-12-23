package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Gabiota2806/clothes-print-agent/internal/config"
	"github.com/Gabiota2806/clothes-print-agent/internal/driver"
	"github.com/Gabiota2806/clothes-print-agent/internal/jobs"
	"github.com/Gabiota2806/clothes-print-agent/internal/security"
)

type rawCall struct {
	printerName string
	data        []byte
	copies      int
}

type pdfCall struct {
	printerName string
	data        []byte
	paper       driver.PaperSize
	copies      int
}

type mockDriver struct {
	mu          sync.Mutex
	osName      string
	printers    []driver.PrinterInfo
	listErr     error
	rawErr      error
	pdfErr      error
	rawCalls    []rawCall
	pdfCalls    []pdfCall
	returnNilSl bool
}

func (m *mockDriver) DetectOS() string {
	if m.osName != "" {
		return m.osName
	}
	return runtime.GOOS
}

func (m *mockDriver) ListPrinters(_ context.Context) ([]driver.PrinterInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, m.listErr
	}
	if m.returnNilSl {
		return nil, nil
	}
	out := make([]driver.PrinterInfo, len(m.printers))
	copy(out, m.printers)
	return out, nil
}

func (m *mockDriver) PrintRaw(_ context.Context, printerName string, data []byte, copies int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rawErr != nil {
		return m.rawErr
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	m.rawCalls = append(m.rawCalls, rawCall{
		printerName: printerName,
		data:        cp,
		copies:      copies,
	})
	return nil
}

func (m *mockDriver) PrintPdf(_ context.Context, printerName string, data []byte, paper driver.PaperSize, copies int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pdfErr != nil {
		return m.pdfErr
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	m.pdfCalls = append(m.pdfCalls, pdfCall{
		printerName: printerName,
		data:        cp,
		paper:       paper,
		copies:      copies,
	})
	return nil
}

type testEnv struct {
	handler http.Handler
	driver  *mockDriver
	pairing *security.PairingManager
	dedup   *jobs.Deduplicator
	now     time.Time
	mu      sync.Mutex
	origin  string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	tEnv := &testEnv{
		now:    time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC),
		origin: "http://localhost:8000",
		driver: &mockDriver{
			osName: "linux",
			printers: []driver.PrinterInfo{
				{Name: "POS-80", IsDefault: true, Status: "idle", DriverType: "mock"},
			},
		},
	}

	clock := func() time.Time {
		tEnv.mu.Lock()
		defer tEnv.mu.Unlock()
		return tEnv.now
	}

	pairing, err := security.NewPairingManager(security.PairingManagerOptions{
		TokensFile:  filepath.Join(t.TempDir(), "tokens.json"),
		CodeTTL:     config.DefaultPairingCodeTTL,
		MaxAttempts: config.DefaultMaxPairingAttempts,
		Clock:       clock,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	dedup := jobs.NewDeduplicator(config.DefaultDeduplicationTTL, clock)
	matcher := security.NewOriginMatcher([]string{tEnv.origin, "https://*.trycloudflare.com"})

	tEnv.pairing = pairing
	tEnv.dedup = dedup
	tEnv.handler = NewHandler(Dependencies{
		Driver:        tEnv.driver,
		Pairing:       pairing,
		Deduplicator:  dedup,
		OriginMatcher: matcher,
		Version:       "1.2.3-test",
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	return tEnv
}

func (e *testEnv) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

func (e *testEnv) do(t *testing.T, method, path, origin, token string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("X-Agent-Token", token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) pairToken(t *testing.T) string {
	t.Helper()
	code, _ := e.pairing.ActiveCode()
	tok, err := e.pairing.Pair(code, "Test POS", e.origin)
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	return tok
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("unmarshal %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestOptionsPreflightPNA(t *testing.T) {
	env := newTestEnv(t)

	rec := env.do(t, http.MethodOptions, "/v1/print", env.origin, "", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Private-Network"); got != "true" {
		t.Fatalf("expected PNA header true, got %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != env.origin {
		t.Fatalf("expected ACAO %q, got %q", env.origin, got)
	}
}

func TestDisallowedOriginReturns403(t *testing.T) {
	env := newTestEnv(t)

	cases := []struct {
		method string
		path   string
		origin string
	}{
		{http.MethodGet, "/v1/health", "https://evil.example.com"},
		{http.MethodPost, "/v1/pair", "https://evil.example.com"},
		{http.MethodPost, "/v1/print", "https://evil.example.com"},
		{http.MethodGet, "/v1/health", ""},
	}
	for _, tc := range cases {
		rec := env.do(t, tc.method, tc.path, tc.origin, "", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s origin=%q: expected 403, got %d (%s)", tc.method, tc.path, tc.origin, rec.Code, rec.Body.String())
		}
		resp := decodeBody[errorResponse](t, rec)
		if resp.Code != "origin_forbidden" {
			t.Fatalf("expected origin_forbidden, got %q", resp.Code)
		}
	}
}

func TestProtectedEndpointsRequireValidToken(t *testing.T) {
	env := newTestEnv(t)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/printers"},
		{http.MethodPost, "/v1/print"},
		{http.MethodPost, "/v1/drawer/open"},
	}

	for _, ep := range endpoints {
		for _, tok := range []string{"", "not-a-valid-token"} {
			rec := env.do(t, ep.method, ep.path, env.origin, tok, nil)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s token=%q: expected 401, got %d", ep.method, ep.path, tok, rec.Code)
			}
			resp := decodeBody[errorResponse](t, rec)
			if resp.Code != "invalid_token" {
				t.Fatalf("expected code invalid_token, got %q", resp.Code)
			}
		}
	}
}

func TestFullPairingFlow(t *testing.T) {
	env := newTestEnv(t)

	rec := env.do(t, http.MethodGet, "/v1/health", env.origin, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("health expected 200, got %d", rec.Code)
	}
	h1 := decodeBody[healthResponse](t, rec)
	if !h1.OK || h1.Authenticated || h1.PairedCount != 0 || h1.Version != "1.2.3-test" || h1.OS != "linux" {
		t.Fatalf("unexpected initial health: %+v", h1)
	}

	code, _ := env.pairing.ActiveCode()
	longLabel := "  " + strings.Repeat("á", 120) + "  "
	pairBody, _ := json.Marshal(pairRequest{Code: code, Label: longLabel})
	rec = env.do(t, http.MethodPost, "/v1/pair", env.origin, "", pairBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	pResp := decodeBody[pairResponse](t, rec)
	if len(pResp.Token) != 64 {
		t.Fatalf("expected 64-char hex token, got len=%d (%q)", len(pResp.Token), pResp.Token)
	}
	if _, err := hex.DecodeString(pResp.Token); err != nil {
		t.Fatalf("expected valid hex token, got err=%v", err)
	}
	if len([]rune(pResp.Label)) != 100 {
		t.Fatalf("expected label clamped to 100 runes, got %d", len([]rune(pResp.Label)))
	}

	// Default label normalization check.
	code2, _ := env.pairing.ActiveCode()
	pairBody2, _ := json.Marshal(pairRequest{Code: code2, Label: "   "})
	rec = env.do(t, http.MethodPost, "/v1/pair", env.origin, "", pairBody2)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair default label expected 200, got %d", rec.Code)
	}
	if got := decodeBody[pairResponse](t, rec).Label; got != "Browser" {
		t.Fatalf("expected default label Browser, got %q", got)
	}

	rec = env.do(t, http.MethodGet, "/v1/health", env.origin, pResp.Token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated health expected 200, got %d", rec.Code)
	}
	h2 := decodeBody[healthResponse](t, rec)
	if !h2.Authenticated || h2.PairedCount != 2 {
		t.Fatalf("unexpected authenticated health: %+v", h2)
	}

	rec = env.do(t, http.MethodGet, "/v1/printers", env.origin, pResp.Token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("printers expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	prResp := decodeBody[printersResponse](t, rec)
	if len(prResp.Printers) != 1 || prResp.Printers[0].Name != "POS-80" {
		t.Fatalf("unexpected printers: %+v", prResp.Printers)
	}

	// Nil slice from driver serializes as [] not null.
	env.driver.returnNilSl = true
	rec = env.do(t, http.MethodGet, "/v1/printers", env.origin, pResp.Token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("printers nil slice expected 200, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"printers":null`) {
		t.Fatalf("expected empty JSON array, got %s", rec.Body.String())
	}
}

func TestPairingErrors(t *testing.T) {
	env := newTestEnv(t)

	// Non-6-digit codes -> 400
	for _, bad := range []string{"", "12345", "1234567", "12ab56", " 12345"} {
		body, _ := json.Marshal(pairRequest{Code: bad})
		rec := env.do(t, http.MethodPost, "/v1/pair", env.origin, "", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code=%q: expected 400, got %d", bad, rec.Code)
		}
	}

	// Expired code -> 401 expired_code
	code, _ := env.pairing.ActiveCode()
	env.advance(config.DefaultPairingCodeTTL + time.Second)
	body, _ := json.Marshal(pairRequest{Code: code})
	rec := env.do(t, http.MethodPost, "/v1/pair", env.origin, "", body)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired expected 401, got %d", rec.Code)
	}
	if resp := decodeBody[errorResponse](t, rec); resp.Code != "expired_code" {
		t.Fatalf("expected expired_code, got %q", resp.Code)
	}

	// Single-use code reuse -> 401 invalid_code
	freshCode, _, err := env.pairing.RegenerateCode()
	if err != nil {
		t.Fatalf("RegenerateCode: %v", err)
	}
	body, _ = json.Marshal(pairRequest{Code: freshCode})
	if rec := env.do(t, http.MethodPost, "/v1/pair", env.origin, "", body); rec.Code != http.StatusOK {
		t.Fatalf("first pair expected 200, got %d", rec.Code)
	}
	rec = env.do(t, http.MethodPost, "/v1/pair", env.origin, "", body)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("reuse expected 401, got %d", rec.Code)
	}
	if resp := decodeBody[errorResponse](t, rec); resp.Code != "invalid_code" {
		t.Fatalf("expected invalid_code on reuse, got %q", resp.Code)
	}
}

func TestPairingTooManyAttempts(t *testing.T) {
	env := newTestEnv(t)
	active, _ := env.pairing.ActiveCode()
	wrong := "000000"
	if active == wrong {
		wrong = "111111"
	}
	body, _ := json.Marshal(pairRequest{Code: wrong})

	for i := 0; i < config.DefaultMaxPairingAttempts-1; i++ {
		rec := env.do(t, http.MethodPost, "/v1/pair", env.origin, "", body)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, rec.Code)
		}
		if resp := decodeBody[errorResponse](t, rec); resp.Code != "invalid_code" {
			t.Fatalf("attempt %d: expected invalid_code, got %q", i+1, resp.Code)
		}
	}

	rec := env.do(t, http.MethodPost, "/v1/pair", env.origin, "", body)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("final attempt: expected 401, got %d", rec.Code)
	}
	if resp := decodeBody[errorResponse](t, rec); resp.Code != "too_many_attempts" {
		t.Fatalf("expected too_many_attempts, got %q", resp.Code)
	}
}

func TestPrintRawPDFDedupAndRetry(t *testing.T) {
	env := newTestEnv(t)
	token := env.pairToken(t)

	rawPayload := []byte{0x1B, 0x40, 'H', 'e', 'l', 'l', 'o', '\n'}
	rawReq, _ := json.Marshal(printRequest{
		JobID:         "job-raw-1",
		PrinterName:   "POS-80",
		Format:        "raw",
		ContentBase64: base64.StdEncoding.EncodeToString(rawPayload),
		Copies:        0, // defaults to 1
	})

	rec := env.do(t, http.MethodPost, "/v1/print", env.origin, token, rawReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("raw print expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	pr := decodeBody[printResponse](t, rec)
	if !pr.Printed || pr.Deduplicated || pr.JobID != "job-raw-1" {
		t.Fatalf("unexpected raw print response: %+v", pr)
	}
	if len(env.driver.rawCalls) != 1 {
		t.Fatalf("expected 1 raw call, got %d", len(env.driver.rawCalls))
	}
	if !bytes.Equal(env.driver.rawCalls[0].data, rawPayload) || env.driver.rawCalls[0].copies != 1 {
		t.Fatalf("unexpected raw call: %+v", env.driver.rawCalls[0])
	}

	// Duplicate within 3s -> deduplicated: true, driver not called again.
	rec = env.do(t, http.MethodPost, "/v1/print", env.origin, token, rawReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("dup print expected 200, got %d", rec.Code)
	}
	prDup := decodeBody[printResponse](t, rec)
	if !prDup.Printed || !prDup.Deduplicated || prDup.JobID != "job-raw-1" {
		t.Fatalf("unexpected dup response: %+v", prDup)
	}
	if len(env.driver.rawCalls) != 1 {
		t.Fatalf("expected driver called once, got %d", len(env.driver.rawCalls))
	}

	// PDF print with paper size and copies.
	pdfPayload := []byte("%PDF-1.4 sample")
	pdfReq, _ := json.Marshal(printRequest{
		JobID:         "job-pdf-1",
		PrinterName:   "POS-80",
		Format:        "pdf",
		ContentBase64: base64.StdEncoding.EncodeToString(pdfPayload),
		Copies:        3,
		Paper:         driver.PaperSize{WidthMM: 80, HeightMM: 200},
	})
	rec = env.do(t, http.MethodPost, "/v1/print", env.origin, token, pdfReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("pdf print expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if len(env.driver.pdfCalls) != 1 {
		t.Fatalf("expected 1 pdf call, got %d", len(env.driver.pdfCalls))
	}
	pc := env.driver.pdfCalls[0]
	if !bytes.Equal(pc.data, pdfPayload) || pc.copies != 3 || pc.paper.WidthMM != 80 || pc.paper.HeightMM != 200 {
		t.Fatalf("unexpected pdf call: %+v", pc)
	}

	// Driver error releases job_id so retry succeeds immediately.
	env.driver.rawErr = errors.New("usb disconnected")
	retryReq, _ := json.Marshal(printRequest{
		JobID:         "job-retry-1",
		PrinterName:   "POS-80",
		Format:        "raw",
		ContentBase64: base64.StdEncoding.EncodeToString(rawPayload),
		Copies:        1,
	})
	rec = env.do(t, http.MethodPost, "/v1/print", env.origin, token, retryReq)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("driver error expected 500, got %d", rec.Code)
	}
	if resp := decodeBody[errorResponse](t, rec); resp.Code != "driver_error" {
		t.Fatalf("expected driver_error, got %q", resp.Code)
	}

	env.driver.rawErr = nil
	rec = env.do(t, http.MethodPost, "/v1/print", env.origin, token, retryReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if prRetry := decodeBody[printResponse](t, rec); !prRetry.Printed || prRetry.Deduplicated {
		t.Fatalf("expected non-deduplicated retry success, got %+v", prRetry)
	}
}

func TestPrintValidationAndErrors(t *testing.T) {
	env := newTestEnv(t)
	token := env.pairToken(t)
	validB64 := base64.StdEncoding.EncodeToString([]byte("data"))

	cases := []struct {
		name string
		req  printRequest
	}{
		{"empty job_id", printRequest{PrinterName: "POS-80", Format: "raw", ContentBase64: validB64}},
		{"empty printer", printRequest{JobID: "j1", Format: "raw", ContentBase64: validB64}},
		{"invalid format", printRequest{JobID: "j2", PrinterName: "POS-80", Format: "zpl", ContentBase64: validB64}},
		{"invalid base64", printRequest{JobID: "j3", PrinterName: "POS-80", Format: "raw", ContentBase64: "%%%not-b64%%%"}},
		{"copies > 60", printRequest{JobID: "j4", PrinterName: "POS-80", Format: "raw", ContentBase64: validB64, Copies: config.MaxCopies + 1}},
		{"negative copies", printRequest{JobID: "j5", PrinterName: "POS-80", Format: "raw", ContentBase64: validB64, Copies: -1}},
		{"negative pdf width", printRequest{JobID: "j6", PrinterName: "POS-80", Format: "pdf", ContentBase64: validB64, Paper: driver.PaperSize{WidthMM: -1}}},
		{"negative pdf height", printRequest{JobID: "j7", PrinterName: "POS-80", Format: "pdf", ContentBase64: validB64, Paper: driver.PaperSize{HeightMM: -5}}},
	}

	for _, tc := range cases {
		body, _ := json.Marshal(tc.req)
		rec := env.do(t, http.MethodPost, "/v1/print", env.origin, token, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
		if resp := decodeBody[errorResponse](t, rec); resp.Code != "invalid_request" {
			t.Fatalf("%s: expected invalid_request, got %q", tc.name, resp.Code)
		}
	}

	// Unknown printer -> 404
	env.driver.rawErr = driver.ErrPrinterNotFound
	body, _ := json.Marshal(printRequest{
		JobID:         "j-404",
		PrinterName:   "NO-SUCH",
		Format:        "raw",
		ContentBase64: validB64,
		Copies:        1,
	})
	rec := env.do(t, http.MethodPost, "/v1/print", env.origin, token, body)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown printer expected 404, got %d", rec.Code)
	}
	if resp := decodeBody[errorResponse](t, rec); resp.Code != "printer_not_found" {
		t.Fatalf("expected printer_not_found, got %q", resp.Code)
	}
	env.driver.rawErr = nil

	// Oversized > 10 MB body -> 413
	hugeJSON := `{"job_id":"j-big","printer_name":"POS-80","format":"raw","content_base64":"` + strings.Repeat("A", config.MaxPrintBodyBytes+1024) + `"}`
	rec = env.do(t, http.MethodPost, "/v1/print", env.origin, token, []byte(hugeJSON))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body expected 413, got %d", rec.Code)
	}
	if resp := decodeBody[errorResponse](t, rec); resp.Code != "payload_too_large" {
		t.Fatalf("expected payload_too_large, got %q", resp.Code)
	}
}

func TestDrawerOpen(t *testing.T) {
	env := newTestEnv(t)
	token := env.pairToken(t)

	// Default pulse: pin 0, on 25 (0x19), off 250 (0xFA)
	body, _ := json.Marshal(drawerOpenRequest{PrinterName: "POS-80"})
	rec := env.do(t, http.MethodPost, "/v1/drawer/open", env.origin, token, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("drawer default expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	dResp := decodeBody[drawerOpenResponse](t, rec)
	if !dResp.Opened || dResp.Deduplicated {
		t.Fatalf("unexpected drawer response: %+v", dResp)
	}
	wantDefault := []byte{0x1B, 0x70, 0x00, 0x19, 0xFA}
	if len(env.driver.rawCalls) != 1 || !bytes.Equal(env.driver.rawCalls[0].data, wantDefault) {
		t.Fatalf("expected pulse %x, got calls=%+v", wantDefault, env.driver.rawCalls)
	}

	// Custom pin 1 with dedup job_id
	pin1, on, off := 1, 50, 120
	customBody, _ := json.Marshal(drawerOpenRequest{
		PrinterName: "POS-80",
		Pin:         &pin1,
		OnTime:      &on,
		OffTime:     &off,
		JobID:       "drw-1",
	})
	rec = env.do(t, http.MethodPost, "/v1/drawer/open", env.origin, token, customBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("drawer custom expected 200, got %d", rec.Code)
	}
	wantCustom := []byte{0x1B, 0x70, 0x01, 50, 120}
	if !bytes.Equal(env.driver.rawCalls[1].data, wantCustom) {
		t.Fatalf("expected custom pulse %x, got %x", wantCustom, env.driver.rawCalls[1].data)
	}

	// Duplicate drawer job_id within TTL
	rec = env.do(t, http.MethodPost, "/v1/drawer/open", env.origin, token, customBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("drawer dup expected 200, got %d", rec.Code)
	}
	if resp := decodeBody[drawerOpenResponse](t, rec); !resp.Opened || !resp.Deduplicated {
		t.Fatalf("expected deduplicated drawer response, got %+v", resp)
	}
	if len(env.driver.rawCalls) != 2 {
		t.Fatalf("expected 2 raw calls after dedup, got %d", len(env.driver.rawCalls))
	}

	// Invalid parameters -> 400
	badPin, badZero, badHigh := 2, 0, 256
	badCases := []drawerOpenRequest{
		{PrinterName: "POS-80", Pin: &badPin},
		{PrinterName: "POS-80", OnTime: &badZero},
		{PrinterName: "POS-80", OnTime: &badHigh},
		{PrinterName: "POS-80", OffTime: &badZero},
		{PrinterName: "POS-80", OffTime: &badHigh},
		{PrinterName: "   "},
	}
	for i, req := range badCases {
		b, _ := json.Marshal(req)
		rec = env.do(t, http.MethodPost, "/v1/drawer/open", env.origin, token, b)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad case %d: expected 400, got %d", i, rec.Code)
		}
	}

	// Driver error releases dedup key so retry succeeds.
	env.driver.rawErr = errors.New("busy")
	retryBody, _ := json.Marshal(drawerOpenRequest{PrinterName: "POS-80", JobID: "drw-retry"})
	rec = env.do(t, http.MethodPost, "/v1/drawer/open", env.origin, token, retryBody)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("drawer error expected 500, got %d", rec.Code)
	}
	env.driver.rawErr = nil
	rec = env.do(t, http.MethodPost, "/v1/drawer/open", env.origin, token, retryBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("drawer retry expected 200, got %d", rec.Code)
	}
	if resp := decodeBody[drawerOpenResponse](t, rec); !resp.Opened || resp.Deduplicated {
		t.Fatalf("expected non-deduplicated retry success, got %+v", resp)
	}
}
