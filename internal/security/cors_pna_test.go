package security

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func assertVaryHeaders(t *testing.T, h http.Header) {
	t.Helper()
	varies := h.Values("Vary")
	if !slices.Contains(varies, "Origin") {
		t.Errorf("expected Vary header to include Origin, got %v", varies)
	}
	if !slices.Contains(varies, "Access-Control-Request-Private-Network") {
		t.Errorf("expected Vary header to include Access-Control-Request-Private-Network, got %v", varies)
	}
}

func assertOriginForbidden(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected status 403, got %d (body: %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("expected Content-Type application/json, got %q", ct)
	}
	assertVaryHeaders(t, rec.Header())

	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode error JSON %q: %v", rec.Body.String(), err)
	}
	if payload["code"] != "origin_forbidden" {
		t.Errorf("expected error code origin_forbidden, got %q", payload["code"])
	}
	if payload["error"] != "origin not allowed" {
		t.Errorf("expected error message 'origin not allowed', got %q", payload["error"])
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("expected no Access-Control-Allow-Origin header, got %q", got)
	}
}

func TestCORSAllowedExactOrigin(t *testing.T) {
	matcher := NewOriginMatcher([]string{"https://app.example.com", "http://localhost:8080"})
	called := false
	handler := CORSPNAMiddleware(matcher)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/print", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if !called {
		t.Fatal("expected next handler to be called")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("expected Access-Control-Allow-Origin https://app.example.com, got %q", got)
	}
	assertVaryHeaders(t, rec.Header())
}

func TestCORSDisallowedOrigin(t *testing.T) {
	matcher := NewOriginMatcher([]string{"https://app.example.com"})
	called := false
	handler := CORSPNAMiddleware(matcher)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("expected next handler NOT to be called")
	}
	assertOriginForbidden(t, rec)
}

func TestCORSMissingOriginHeader(t *testing.T) {
	matcher := NewOriginMatcher([]string{"https://app.example.com"})
	called := false
	handler := CORSPNAMiddleware(matcher)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("expected next handler NOT to be called")
	}
	assertOriginForbidden(t, rec)
}

func TestCORSNullOriginRejected(t *testing.T) {
	matcher := NewOriginMatcher([]string{"null", "NULL", "https://app.example.com"})
	for _, origin := range []string{"null", "NULL", "Null"} {
		t.Run(origin, func(t *testing.T) {
			called := false
			handler := CORSPNAMiddleware(matcher)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/status", nil)
			req.Header.Set("Origin", origin)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if called {
				t.Fatal("expected next handler NOT to be called")
			}
			assertOriginForbidden(t, rec)
		})
	}
}

func TestCORSPreflightAllowedOrigin(t *testing.T) {
	matcher := NewOriginMatcher([]string{"https://app.example.com"})
	called := false
	handler := CORSPNAMiddleware(matcher)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodOptions, "/print", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Private-Network", "true")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("expected next handler NOT to be called on OPTIONS preflight")
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d", rec.Code)
	}
	assertVaryHeaders(t, rec.Header())

	checks := map[string]string{
		"Access-Control-Allow-Origin":          "https://app.example.com",
		"Access-Control-Allow-Methods":         "GET, POST, OPTIONS",
		"Access-Control-Allow-Headers":         "Content-Type, X-Agent-Token",
		"Access-Control-Allow-Private-Network": "true",
		"Access-Control-Max-Age":               "600",
	}
	for header, want := range checks {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("header %s = %q, want %q", header, got, want)
		}
	}
}

func TestCORSPreflightDisallowedOrigin(t *testing.T) {
	matcher := NewOriginMatcher([]string{"https://app.example.com"})
	called := false
	handler := CORSPNAMiddleware(matcher)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodOptions, "/print", nil)
	req.Header.Set("Origin", "https://attacker.example.com")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("expected next handler NOT to be called on disallowed OPTIONS preflight")
	}
	assertOriginForbidden(t, rec)
}

func TestCORSNilMatcherRejected(t *testing.T) {
	called := false
	handler := CORSPNAMiddleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("expected next handler NOT to be called when matcher is nil")
	}
	assertOriginForbidden(t, rec)
}

func TestOriginMatcherNilReturnsFalse(t *testing.T) {
	var m *OriginMatcher
	if m.IsAllowed("https://app.example.com") {
		t.Fatal("expected nil OriginMatcher to reject origin")
	}
}

func TestOriginMatcherWildcardSubdomain(t *testing.T) {
	matcher := NewOriginMatcher([]string{
		"https://*.trycloudflare.com",
		"http://*.local.test:8080",
	})

	cases := []struct {
		origin string
		want   bool
	}{
		{"https://foo-bar.trycloudflare.com", true},
		{"https://a.b.trycloudflare.com", true},
		{"HTTPS://Foo-Bar.TryCloudflare.COM", true},
		{"https://trycloudflare.com", false},
		{"http://foo.trycloudflare.com", false},
		{"https://evil-trycloudflare.com", false},
		{"https://.trycloudflare.com", false},
		{"https://foo.trycloudflare.com.", false},
		{"https://foo.trycloudflare.com:443", false},
		{"https://-bad.trycloudflare.com", false},
		{"https://bad-.trycloudflare.com", false},
		{"https://a..trycloudflare.com", false},
		{"https://*.trycloudflare.com", false},
		{"http://app.local.test:8080", true},
		{"http://app.local.test", false},
		{"http://app.local.test:9090", false},
		{"https://app.local.test:8080", false},
	}

	for _, tc := range cases {
		if got := matcher.IsAllowed(tc.origin); got != tc.want {
			t.Errorf("IsAllowed(%q) = %v, want %v", tc.origin, got, tc.want)
		}
	}
}

func TestOriginMatcherIgnoresStarAndInvalidPatterns(t *testing.T) {
	matcher := NewOriginMatcher([]string{
		"*",
		"https://*",
		"https://*.*",
		"https://*foo.example.com",
		"https://sub.*.example.com",
		"https://example.com/path",
		"https://example.com/",
		"https://example.com?a=1",
		"https://example.com#frag",
		"https://user:pass@example.com",
		"ftp://example.com",
		"https://allowed.example.com",
	})

	allowed := []string{
		"https://allowed.example.com",
	}
	for _, origin := range allowed {
		if !matcher.IsAllowed(origin) {
			t.Errorf("expected %q to be allowed", origin)
		}
	}

	rejected := []string{
		"https://arbitrary.example.net",
		"https://example.com",
		"https://foo.example.com",
		"https://sub.bar.example.com",
		"ftp://example.com",
		"https://allowed.example.com:443",
	}
	for _, origin := range rejected {
		if matcher.IsAllowed(origin) {
			t.Errorf("expected %q to be rejected", origin)
		}
	}
}

func TestOriginMatcherRejectsMalformedOrigins(t *testing.T) {
	matcher := NewOriginMatcher([]string{
		"https://app.example.com",
		"http://localhost:8080",
	})

	rejected := []string{
		"",
		"null",
		"NULL",
		" https://app.example.com",
		"https://app.example.com ",
		"https://app.example.com/",
		"https://app.example.com/api",
		"https://app.example.com?foo=bar",
		"https://app.example.com?",
		"https://app.example.com#section",
		"https://app.example.com#",
		"https://user:pass@app.example.com",
		"https://app.example.com.",
		"https://app.example.com:",
		"ftp://app.example.com",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"ws://app.example.com",
		"wss://app.example.com",
		"app.example.com",
		"https://app.example.com:443",
		"http://localhost",
	}

	for _, origin := range rejected {
		if matcher.IsAllowed(origin) {
			t.Errorf("expected malformed origin %q to be rejected", origin)
		}
	}
}
