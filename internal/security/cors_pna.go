package security

import (
	"net/http"
	"net/url"
	"strings"
)

type parsedOrigin struct {
	scheme string
	host   string
	port   string
}

type OriginMatcher struct {
	exact     map[parsedOrigin]struct{}
	wildcards []parsedOrigin // host stores the base domain without "*."
}

// NewOriginMatcher constructs an OriginMatcher from exact and leading-wildcard
// origin patterns. Wildcard "*" and invalid patterns are silently ignored.
func NewOriginMatcher(patterns []string) *OriginMatcher {
	m := &OriginMatcher{
		exact: make(map[parsedOrigin]struct{}),
	}

	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "" || p == "*" || strings.EqualFold(p, "null") {
			continue
		}

		parsed, isWildcard, ok := parsePattern(p)
		if !ok {
			continue
		}

		if isWildcard {
			m.wildcards = append(m.wildcards, parsed)
		} else {
			m.exact[parsed] = struct{}{}
		}
	}

	return m
}

// IsAllowed reports whether origin matches one of the configured allowed origins.
func (m *OriginMatcher) IsAllowed(origin string) bool {
	if m == nil {
		return false
	}

	parsed, ok := parseOrigin(origin)
	if !ok {
		return false
	}

	if _, exists := m.exact[parsed]; exists {
		return true
	}

	for _, wc := range m.wildcards {
		if parsed.scheme != wc.scheme || parsed.port != wc.port {
			continue
		}
		suffix := "." + wc.host
		if !strings.HasSuffix(parsed.host, suffix) {
			continue
		}
		sub := strings.TrimSuffix(parsed.host, suffix)
		if isValidSubdomain(sub) {
			return true
		}
	}

	return false
}

// CORSPNAMiddleware enforces strict origin validation and handles Private Network
// Access (PNA) preflight requests.
func CORSPNAMiddleware(matcher *OriginMatcher) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Origin")
			w.Header().Add("Vary", "Access-Control-Request-Private-Network")

			origin := r.Header.Get("Origin")
			if matcher == nil || !matcher.IsAllowed(origin) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"origin not allowed","code":"origin_forbidden"}`))
				return
			}

			w.Header().Set("Access-Control-Allow-Origin", origin)

			if r.Method == http.MethodOptions {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Agent-Token")
				w.Header().Set("Access-Control-Allow-Private-Network", "true")
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func parsePattern(raw string) (parsedOrigin, bool, bool) {
	parsed, ok := parseOriginParts(raw, true)
	if !ok {
		return parsedOrigin{}, false, false
	}

	if strings.HasPrefix(parsed.host, "*.") {
		base := strings.TrimPrefix(parsed.host, "*.")
		if base == "" || strings.Contains(base, "*") || !isValidDomain(base) {
			return parsedOrigin{}, false, false
		}
		parsed.host = base
		return parsed, true, true
	}

	if strings.Contains(parsed.host, "*") {
		return parsedOrigin{}, false, false
	}

	return parsed, false, true
}

func parseOrigin(raw string) (parsedOrigin, bool) {
	return parseOriginParts(raw, false)
}

func parseOriginParts(raw string, allowLeadingWildcard bool) (parsedOrigin, bool) {
	if raw == "" || strings.EqualFold(raw, "null") {
		return parsedOrigin{}, false
	}
	if strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, " \t\r\n?#") {
		return parsedOrigin{}, false
	}

	u, err := url.Parse(raw)
	if err != nil {
		return parsedOrigin{}, false
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return parsedOrigin{}, false
	}

	if u.Host == "" || strings.HasSuffix(u.Host, ":") {
		return parsedOrigin{}, false
	}

	if u.Path != "" || u.RawPath != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.RawFragment != "" || u.User != nil {
		return parsedOrigin{}, false
	}

	host := strings.ToLower(u.Hostname())
	if host == "" || strings.HasSuffix(host, ".") || strings.HasPrefix(host, ".") {
		return parsedOrigin{}, false
	}

	if !allowLeadingWildcard && strings.Contains(host, "*") {
		return parsedOrigin{}, false
	}

	if allowLeadingWildcard && strings.Contains(host, "*") {
		if !strings.HasPrefix(host, "*.") || strings.Contains(strings.TrimPrefix(host, "*."), "*") {
			return parsedOrigin{}, false
		}
	}

	return parsedOrigin{
		scheme: scheme,
		host:   host,
		port:   u.Port(),
	}, true
}

func isValidSubdomain(sub string) bool {
	return isValidDomain(sub)
}

func isValidDomain(domain string) bool {
	if domain == "" || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}

	labels := strings.Split(domain, ".")
	for _, label := range labels {
		if !isValidLabel(label) {
			return false
		}
	}

	return true
}

func isValidLabel(label string) bool {
	if len(label) == 0 || len(label) > 63 {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' {
			return false
		}
	}
	return true
}
