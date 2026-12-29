package middleware

import (
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// CSRFConfig controls cross-origin and content-type enforcement for state-changing requests.
type CSRFConfig struct {
	TrustedProxyCIDRs []string
}

// CSRFProtection enforces browser request metadata (Sec-Fetch-Site or
// Origin/Referer), trusted-proxy aware origin matching, and JSON Content-Type
// checks for mutating requests and the Pico WebSocket upgrade.
func CSRFProtection(cfg CSRFConfig, next http.Handler) (http.Handler, error) {
	resolver, err := NewClientIPResolver(cfg.TrustedProxyCIDRs)
	if err != nil {
		return nil, err
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := canonicalCSRFPath(r.URL.Path)
		isWS := p == "/pico/ws"
		isMutating := isMutatingMethod(r.Method)
		if !isMutating && !isWS {
			next.ServeHTTP(w, r)
			return
		}

		if CrossSiteMutation(r, resolver) {
			rejectCSRF(w, r, "cross-site request rejected")
			return
		}

		// Mutating /api/ requests with a body must use application/json.
		// Multipart upload routes and bodyless requests are exempt.
		if isMutating && strings.HasPrefix(p, "/api/") &&
			!isCSRFExemptPath(p) && hasRequestBody(r) &&
			!isJSONContentType(r.Header.Get("Content-Type")) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnsupportedMediaType)
			_, _ = w.Write([]byte(`{"error":"Content-Type must be application/json"}`))
			return
		}

		next.ServeHTTP(w, r)
	}), nil
}

// CrossSiteMutation reports whether a browser-originated state-changing
// request is cross-site. Sec-Fetch-Site is authoritative when present;
// otherwise Origin/Referer must match the effective external origin, which
// honors X-Forwarded-Host/Proto only from a trusted proxy peer. Requests that
// carry a dashboard session cookie but none of the three browser metadata
// headers are rejected; pre-auth requests without metadata (for example the
// bootstrap setup flow) remain allowed so the setup token stays usable.
func CrossSiteMutation(r *http.Request, resolver *ClientIPResolver) bool {
	if r == nil {
		return true
	}
	if fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); fetchSite != "" {
		return fetchSite != "same-origin"
	}
	for _, raw := range []string{r.Header.Get("Origin"), r.Header.Get("Referer")} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		return !requestOriginMatches(r, raw, resolver)
	}
	_, err := r.Cookie(LauncherDashboardCookieName)
	return err == nil
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func canonicalCSRFPath(raw string) string {
	if raw == "" {
		return "/"
	}
	cleaned := path.Clean("/" + raw)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func isCSRFExemptPath(p string) bool {
	return p == "/api/skills/import" ||
		p == "/api/memory/backups/upload" ||
		p == "/api/knowledge/documents/upload"
}

func hasRequestBody(r *http.Request) bool {
	if r.ContentLength != 0 {
		return true
	}
	return strings.TrimSpace(r.Header.Get("Transfer-Encoding")) != ""
}

func isJSONContentType(raw string) bool {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "application/json")
}

func requestOriginMatches(r *http.Request, rawOrigin string, resolver *ClientIPResolver) bool {
	rawOrigin = strings.TrimSpace(rawOrigin)
	if rawOrigin == "" || strings.ContainsAny(rawOrigin, " \t\r\n") {
		return false
	}
	u, err := url.Parse(rawOrigin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	originScheme := strings.ToLower(u.Scheme)
	if originScheme != "http" && originScheme != "https" {
		return false
	}
	originHostPort := normalizeHostPort(u.Host, originScheme)
	if originHostPort == "" {
		return false
	}
	targetHost := effectiveTargetHost(r, resolver)
	targetScheme := requestScheme(r, resolver)
	if fwdProto := forwardedProto(r, resolver); fwdProto == "https" || fwdProto == "http" {
		targetScheme = fwdProto
	}
	targetHostPort := normalizeHostPort(targetHost, targetScheme)
	if targetHostPort == "" {
		return false
	}
	return strings.EqualFold(originHostPort, targetHostPort)
}

func effectiveTargetHost(r *http.Request, resolver *ClientIPResolver) string {
	if isTrustedProxyRequest(r, resolver) {
		if xfh := forwardedHost(r); xfh != "" {
			return xfh
		}
	}
	return strings.TrimSpace(r.Host)
}

// isTrustedProxyRequest reports whether r came from a configured trusted proxy.
func isTrustedProxyRequest(r *http.Request, resolver *ClientIPResolver) bool {
	return resolver != nil && resolver.IsTrustedPeer(r)
}

func forwardedHost(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if raw == "" {
		raw = forwardedParam(r, "host")
	}
	if i := strings.IndexByte(raw, ','); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

func forwardedProto(r *http.Request, resolver *ClientIPResolver) string {
	if !isTrustedProxyRequest(r, resolver) {
		return ""
	}
	raw := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if raw == "" {
		raw = forwardedParam(r, "proto")
	}
	if i := strings.IndexByte(raw, ','); i >= 0 {
		raw = raw[:i]
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

func forwardedParam(r *http.Request, key string) string {
	v := strings.TrimSpace(r.Header.Get("Forwarded"))
	if v == "" {
		return ""
	}
	first := strings.TrimSpace(strings.Split(v, ",")[0])
	for _, part := range strings.Split(first, ";") {
		part = strings.TrimSpace(part)
		low := strings.ToLower(part)
		if !strings.HasPrefix(low, key+"=") {
			continue
		}
		val := strings.TrimSpace(part[strings.IndexByte(part, '=')+1:])
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		return val
	}
	return ""
}

func requestScheme(r *http.Request, resolver *ClientIPResolver) string {
	if r.TLS != nil {
		return "https"
	}
	if proto := forwardedProto(r, resolver); proto == "https" || proto == "http" {
		return proto
	}
	return "http"
}

func normalizeHostPort(rawHost, scheme string) string {
	rawHost = strings.TrimSpace(rawHost)
	if rawHost == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(rawHost)
	if err != nil {
		host = strings.TrimPrefix(strings.TrimSuffix(rawHost, "]"), "[")
		if strings.Contains(host, ":") {
			// Unbracketed IPv6 literal is allowed without a port.
			host = strings.Trim(host, "[]")
		}
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if host == "" {
		return ""
	}
	return net.JoinHostPort(strings.ToLower(host), port)
}

func rejectCSRF(w http.ResponseWriter, r *http.Request, msg string) {
	if strings.HasPrefix(canonicalCSRFPath(r.URL.Path), "/api/") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"` + msg + `"}`))
		return
	}
	http.Error(w, msg, http.StatusForbidden)
}
