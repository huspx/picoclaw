package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCSRFProtection(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler, err := CSRFProtection(CSRFConfig{
		TrustedProxyCIDRs: []string{"10.0.0.0/8"},
	}, okHandler)
	if err != nil {
		t.Fatalf("CSRFProtection() error = %v", err)
	}

	t.Run("cross_origin_mutating_api_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.RemoteAddr = "127.0.0.1:50000"
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "cross-site request rejected") {
			t.Fatalf("unexpected body: %s", rec.Body.String())
		}
	})

	t.Run("sec_fetch_site_cross_site_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/api/models/0", nil)
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("sec_fetch_site_same_site_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Sec-Fetch-Site", "same-site")
		req.Header.Set("Origin", "http://127.0.0.1:18800")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("sec_fetch_site_same_origin_allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("session_cookie_without_browser_metadata_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.AddCookie(&http.Cookie{Name: LauncherDashboardCookieName, Value: "session"})
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("preauth_without_browser_metadata_allowed_for_setup", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/setup", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("referer_matching_origin_allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Referer", "http://127.0.0.1:18800/config")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("cross_origin_referer_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Referer", "https://evil.example/page")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("cross_origin_pico_ws_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/pico/ws", nil)
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "http://evil.example")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("same_origin_pico_ws_allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/pico/ws", nil)
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "http://127.0.0.1:18800")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("invalid_origin_scheme_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "file:///etc/passwd")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("non_json_content_type_rejected_with_415", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader("a=b"))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "http://127.0.0.1:18800")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("status = %d, want 415, body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Content-Type must be application/json") {
			t.Fatalf("unexpected body: %s", rec.Body.String())
		}
	})

	t.Run("bodyless_mutating_api_allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/pico/token", nil)
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "http://127.0.0.1:18800")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("skills_import_allows_multipart", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/skills/import", strings.NewReader("--boundary--"))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "http://127.0.0.1:18800")
		req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("memory_backup_upload_allows_multipart", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/memory/backups/upload", strings.NewReader("--boundary--"))
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "http://127.0.0.1:18800")
		req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("knowledge_upload_allows_multipart", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodPost,
			"/api/knowledge/documents/upload",
			strings.NewReader("--boundary--"),
		)
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "http://127.0.0.1:18800")
		req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("knowledge_upload_rejects_cross_origin", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodPost,
			"/api/knowledge/documents/upload",
			strings.NewReader("--boundary--"),
		)
		req.Host = "127.0.0.1:18800"
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("same_origin_with_port_allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(`{}`))
		req.Host = "[::1]:18800"
		req.RemoteAddr = "[::1]:54321"
		req.Header.Set("Origin", "http://[::1]:18800")
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("same_origin_via_trusted_proxy_allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.RemoteAddr = "10.0.0.2:40000"
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "claw.example.com")
		req.Header.Set("Origin", "https://claw.example.com:443")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("loopback_peer_is_not_trusted_proxy_by_default", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.RemoteAddr = "127.0.0.1:40000"
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "claw.example.com")
		req.Header.Set("Origin", "https://claw.example.com")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("untrusted_proxy_forwarded_host_ignored", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:18800"
		req.RemoteAddr = "203.0.113.9:40000"
		req.Header.Set("X-Forwarded-Host", "evil.example")
		req.Header.Set("Origin", "http://evil.example")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
}

func TestCSRFProtection_RejectsTraversalPathVariants(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler, err := CSRFProtection(CSRFConfig{}, okHandler)
	if err != nil {
		t.Fatalf("CSRFProtection() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/../api/config", strings.NewReader("a=b"))
	req.Host = "127.0.0.1:18800"
	req.Header.Set("Origin", "http://127.0.0.1:18800")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want 415, body=%s", rec.Code, rec.Body.String())
	}
}
