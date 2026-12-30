package backupsync

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValidateRemoteName(t *testing.T) {
	valid := []string{
		"memory-backup-20261229.tar.gz",
		"full_backup.01.tar.gz",
		"a.tar",
		"backup-1",
	}
	for _, name := range valid {
		if err := ValidateRemoteName(name); err != nil {
			t.Errorf("ValidateRemoteName(%q) unexpected error: %v", name, err)
		}
	}

	invalid := []string{
		"",
		".",
		"..",
		"../secret",
		"foo..bar.tar.gz",
		"dir/file.tar.gz",
		`dir\file.tar.gz`,
		"file name.tar.gz",
		"bad\x00name.tar.gz",
		"bad\nname.tar.gz",
	}
	for _, name := range invalid {
		if err := ValidateRemoteName(name); err == nil {
			t.Errorf("ValidateRemoteName(%q) expected error, got nil", name)
		}
	}
}

func TestSSRFAndURLGuard(t *testing.T) {
	if _, err := NewWebDAVTarget(WebDAVOptions{URL: "http://127.0.0.1:8080/dav"}); err == nil {
		t.Fatal("expected WebDAV 127.0.0.1 to be rejected by default")
	}
	if _, err := NewWebDAVTarget(WebDAVOptions{URL: "http://192.168.1.10/dav"}); err == nil {
		t.Fatal("expected WebDAV 192.168.1.10 to be rejected by default")
	}
	davAllowed, err := NewWebDAVTarget(WebDAVOptions{
		URL:                  "http://192.168.1.10/dav",
		PrivateHostWhitelist: []string{"192.168.1.10"},
	})
	if err != nil {
		t.Fatalf("expected whitelisted WebDAV host to succeed, got: %v", err)
	}
	if davAllowed.guard.client.Timeout != 0 {
		t.Fatalf("expected default client Timeout=0, got %v", davAllowed.guard.client.Timeout)
	}

	if _, err := NewS3Target(S3Options{
		Endpoint:        "http://127.0.0.1:8080",
		Bucket:          "backups",
		AccessKeyID:     "ak",
		SecretAccessKey: "sk",
	}); err == nil {
		t.Fatal("expected S3 127.0.0.1 to be rejected by default")
	}
	if _, err := NewS3Target(S3Options{
		Endpoint:        "http://192.168.1.10",
		Bucket:          "backups",
		AccessKeyID:     "ak",
		SecretAccessKey: "sk",
	}); err == nil {
		t.Fatal("expected S3 192.168.1.10 to be rejected by default")
	}
	if _, err := NewS3Target(S3Options{
		Endpoint:             "http://192.168.1.10",
		Bucket:               "backups",
		AccessKeyID:          "ak",
		SecretAccessKey:      "sk",
		PrivateHostWhitelist: []string{"192.168.1.10"},
	}); err != nil {
		t.Fatalf("expected whitelisted S3 host to succeed, got: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if _, err := NewWebDAVTarget(WebDAVOptions{
		URL:        "http://user:pass@127.0.0.1:8080/dav",
		HTTPClient: srv.Client(),
	}); err == nil {
		t.Fatal("expected WebDAV URL with embedded credentials to be rejected even with custom HTTPClient")
	}
	if _, err := NewS3Target(S3Options{
		Endpoint:        "http://ak:sk@127.0.0.1:8080",
		Bucket:          "backups",
		AccessKeyID:     "ak",
		SecretAccessKey: "sk",
		HTTPClient:      srv.Client(),
	}); err == nil {
		t.Fatal("expected S3 endpoint with embedded credentials to be rejected even with custom HTTPClient")
	}

	if _, err := NewWebDAVTarget(WebDAVOptions{
		URL:               "http://8.8.8.8/dav",
		AllowPrivateHosts: true,
	}); err == nil {
		t.Fatal("expected plaintext HTTP WebDAV to public IP 8.8.8.8 to be rejected")
	}
	if _, err := NewWebDAVTarget(WebDAVOptions{
		URL:        "http://8.8.8.8/dav",
		HTTPClient: srv.Client(),
	}); err == nil {
		t.Fatal("expected plaintext HTTP WebDAV to public IP 8.8.8.8 to be rejected even with custom HTTPClient")
	}
	if _, err := NewS3Target(S3Options{
		Endpoint:          "http://8.8.8.8",
		Bucket:            "backups",
		AccessKeyID:       "ak",
		SecretAccessKey:   "sk",
		AllowPrivateHosts: true,
	}); err == nil {
		t.Fatal("expected plaintext HTTP S3 to public IP 8.8.8.8 to be rejected")
	}
}

func TestBlocksHTTPSDowngradeRedirect(t *testing.T) {
	httpHit := false
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer httpSrv.Close()

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, httpSrv.URL+"/downgraded", http.StatusFound)
	}))
	defer tlsSrv.Close()

	tlsClient := tlsSrv.Client()
	target, err := NewWebDAVTarget(WebDAVOptions{
		URL:        tlsSrv.URL + "/dav",
		HTTPClient: tlsClient,
	})
	if err != nil {
		t.Fatalf("NewWebDAVTarget error: %v", err)
	}
	if tlsClient.CheckRedirect != nil {
		t.Fatal("newHTTPGuard must not mutate caller's http.Client")
	}

	err = target.TestConnection(context.Background())
	if err == nil || !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("expected https->http downgrade rejection, got: %v", err)
	}
	if httpHit {
		t.Fatal("downgraded plaintext HTTP target must not be contacted")
	}
}

func TestWebDAVTargetOperations(t *testing.T) {
	var (
		mu      sync.Mutex
		files   = map[string][]byte{}
		mkcols  []string
		missing bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "alice" || pass != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.Method {
		case "PROPFIND":
			depth := r.Header.Get("Depth")
			if depth == "0" {
				mu.Lock()
				isMissing := missing
				mu.Unlock()
				if isMissing {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(http.StatusMultiStatus)
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>`+
					`<D:multistatus xmlns:D="DAV:"><D:response><D:href>/dav/picoclaw/daily/</D:href>`+
					`<D:propstat><D:status>HTTP/1.1 200 OK</D:status>`+
					`<D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop>`+
					`</D:propstat></D:response></D:multistatus>`)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response>
    <D:href>/dav/picoclaw/daily/</D:href>
    <D:propstat><D:status>HTTP/1.1 200 OK</D:status><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/picoclaw/daily/older.tar.gz</D:href>
    <D:propstat><D:status>HTTP/1.1 200 OK</D:status><D:prop>
      <D:resourcetype/>
      <D:getcontentlength>12</D:getcontentlength>
      <D:getlastmodified>Mon, 28 Dec 2026 10:00:00 GMT</D:getlastmodified>
      <D:getetag>"etag-old"</D:getetag>
    </D:prop></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/picoclaw/daily/newer.tar.gz</D:href>
    <D:propstat><D:status>HTTP/1.1 200 OK</D:status><D:prop>
      <D:resourcetype/>
      <D:getcontentlength>24</D:getcontentlength>
      <D:getlastmodified>Tue, 29 Dec 2026 12:00:00 GMT</D:getlastmodified>
      <D:getetag>"etag-new"</D:getetag>
    </D:prop></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/picoclaw/daily/bad%20name.tar.gz</D:href>
    <D:propstat><D:status>HTTP/1.1 200 OK</D:status><D:prop>
      <D:resourcetype/>
      <D:getcontentlength>5</D:getcontentlength>
    </D:prop></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/picoclaw/daily/subdir/</D:href>
    <D:propstat><D:status>HTTP/1.1 200 OK</D:status><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop></D:propstat>
  </D:response>
</D:multistatus>`)
		case "MKCOL":
			mu.Lock()
			mkcols = append(mkcols, r.URL.Path)
			mu.Unlock()
			if r.URL.Path == "/dav/picoclaw/" {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			mu.Lock()
			files[r.URL.Path] = body
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			mu.Lock()
			data, exists := files[r.URL.Path]
			mu.Unlock()
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			mu.Lock()
			_, exists := files[r.URL.Path]
			delete(files, r.URL.Path)
			mu.Unlock()
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	target, err := NewWebDAVTarget(WebDAVOptions{
		URL:        srv.URL + "/dav",
		Username:   "alice",
		Password:   "secret",
		RemoteDir:  "picoclaw/daily",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewWebDAVTarget error: %v", err)
	}
	if target.Provider() != "webdav" {
		t.Fatalf("expected provider webdav, got %q", target.Provider())
	}

	ctx := context.Background()
	if err := target.TestConnection(ctx); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}

	mu.Lock()
	missing = true
	mu.Unlock()
	if err := target.TestConnection(ctx); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected 404 directory-missing error, got: %v", err)
	}
	mu.Lock()
	missing = false
	mu.Unlock()

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "backup.tar.gz")
	payload := []byte("hello-webdav-backup-data")
	if err := os.WriteFile(srcPath, payload, 0o600); err != nil {
		t.Fatalf("write src file: %v", err)
	}
	if err := target.Upload(ctx, srcPath, "backup.tar.gz"); err != nil {
		t.Fatalf("Upload failed: %v", err)
	}

	mu.Lock()
	gotMKCOL := append([]string(nil), mkcols...)
	gotUploaded := files["/dav/picoclaw/daily/backup.tar.gz"]
	mu.Unlock()
	if len(gotMKCOL) != 2 || gotMKCOL[0] != "/dav/picoclaw/" || gotMKCOL[1] != "/dav/picoclaw/daily/" {
		t.Fatalf("unexpected MKCOL sequence: %v", gotMKCOL)
	}
	if !bytes.Equal(gotUploaded, payload) {
		t.Fatalf("uploaded payload mismatch: got %q", string(gotUploaded))
	}

	entries, err := target.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 filtered entries, got %d: %+v", len(entries), entries)
	}
	if entries[0].Name != "newer.tar.gz" || entries[0].ETag != "etag-new" || entries[0].Size != 24 {
		t.Fatalf("unexpected first entry: %+v", entries[0])
	}
	if entries[1].Name != "older.tar.gz" || entries[1].ETag != "etag-old" || entries[1].Size != 12 {
		t.Fatalf("unexpected second entry: %+v", entries[1])
	}

	dstPath := filepath.Join(tmpDir, "downloaded.tar.gz")
	if err := target.Download(ctx, "backup.tar.gz", dstPath); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	downloaded, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(downloaded, payload) {
		t.Fatalf("downloaded payload mismatch: got %q", string(downloaded))
	}

	if err := target.Delete(ctx, "backup.tar.gz"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if err := target.Delete(ctx, "backup.tar.gz"); err != nil {
		t.Fatalf("Delete of missing file should succeed, got: %v", err)
	}

	badAuth, err := NewWebDAVTarget(WebDAVOptions{
		URL:        srv.URL + "/dav",
		Username:   "alice",
		Password:   "wrong",
		RemoteDir:  "picoclaw/daily",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewWebDAVTarget badAuth error: %v", err)
	}
	if err := badAuth.TestConnection(ctx); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401 auth failure, got: %v", err)
	}
}

func TestS3TargetOperations(t *testing.T) {
	var (
		mu      sync.Mutex
		objects = map[string][]byte{}
		seenMax []string
	)
	emptyHash := sha256Hex(nil)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=test-ak/") ||
			!strings.Contains(auth, "SignedHeaders=") ||
			!strings.Contains(auth, "Signature=") {
			t.Errorf("invalid Authorization header: %q", auth)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Header.Get("X-Amz-Date") == "" {
			t.Errorf("missing X-Amz-Date header")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		payloadHash := r.Header.Get("X-Amz-Content-Sha256")
		if r.Method == http.MethodPut {
			if payloadHash != s3UnsignedPayload {
				t.Errorf("expected PUT X-Amz-Content-Sha256=%s, got %q", s3UnsignedPayload, payloadHash)
			}
		} else if payloadHash != emptyHash {
			t.Errorf("expected %s X-Amz-Content-Sha256=%s, got %q", r.Method, emptyHash, payloadHash)
		}

		q := r.URL.Query()
		if r.Method == http.MethodGet && q.Get("list-type") == "2" {
			if r.URL.Path != "/my-bucket" {
				t.Errorf("unexpected path-style list path: %q", r.URL.Path)
			}
			mu.Lock()
			seenMax = append(seenMax, q.Get("max-keys"))
			mu.Unlock()

			if q.Get("continuation-token") == "page-2" {
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult>
  <IsTruncated>false</IsTruncated>
  <Contents>
    <Key>backups/latest.tar.gz</Key>
    <LastModified>2026-12-29T15:00:00Z</LastModified>
    <ETag>"etag-latest"</ETag>
    <Size>100</Size>
  </Contents>
  <Contents>
    <Key>backups/nested/ignored.tar.gz</Key>
    <LastModified>2026-12-29T16:00:00Z</LastModified>
    <Size>10</Size>
  </Contents>
</ListBucketResult>`)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult>
  <IsTruncated>true</IsTruncated>
  <NextContinuationToken>page-2</NextContinuationToken>
  <Contents>
    <Key>backups/older.tar.gz</Key>
    <LastModified>2026-12-28T10:00:00Z</LastModified>
    <ETag>"etag-older"</ETag>
    <Size>50</Size>
  </Contents>
  <Contents>
    <Key>backups/bad name.tar.gz</Key>
    <LastModified>2026-12-28T11:00:00Z</LastModified>
    <Size>10</Size>
  </Contents>
</ListBucketResult>`)
			return
		}

		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			mu.Lock()
			objects[r.URL.Path] = body
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			mu.Lock()
			data, exists := objects[r.URL.Path]
			mu.Unlock()
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			mu.Lock()
			_, exists := objects[r.URL.Path]
			delete(objects, r.URL.Path)
			mu.Unlock()
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	target, err := NewS3Target(S3Options{
		Endpoint:        srv.URL,
		Region:          "auto",
		Bucket:          "my-bucket",
		Prefix:          "backups",
		AccessKeyID:     "test-ak",
		SecretAccessKey: "test-sk",
		ForcePathStyle:  true,
		HTTPClient:      srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewS3Target error: %v", err)
	}
	if target.Provider() != "s3" {
		t.Fatalf("expected provider s3, got %q", target.Provider())
	}

	ctx := context.Background()
	if err := target.TestConnection(ctx); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	mu.Lock()
	if len(seenMax) == 0 || seenMax[0] != "1" {
		t.Fatalf("expected TestConnection max-keys=1, got %v", seenMax)
	}
	mu.Unlock()

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "archive.tar.gz")
	payload := []byte("hello-s3-backup-payload")
	if err := os.WriteFile(srcPath, payload, 0o600); err != nil {
		t.Fatalf("write src file: %v", err)
	}
	if err := target.Upload(ctx, srcPath, "archive.tar.gz"); err != nil {
		t.Fatalf("Upload failed: %v", err)
	}

	mu.Lock()
	gotUploaded := objects["/my-bucket/backups/archive.tar.gz"]
	mu.Unlock()
	if !bytes.Equal(gotUploaded, payload) {
		t.Fatalf("uploaded S3 payload mismatch: got %q", string(gotUploaded))
	}

	entries, err := target.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries across 2 pages, got %d: %+v", len(entries), entries)
	}
	if entries[0].Name != "latest.tar.gz" || entries[0].ETag != "etag-latest" || entries[0].Size != 100 {
		t.Fatalf("unexpected first S3 entry: %+v", entries[0])
	}
	if entries[1].Name != "older.tar.gz" || entries[1].ETag != "etag-older" || entries[1].Size != 50 {
		t.Fatalf("unexpected second S3 entry: %+v", entries[1])
	}
	wantTime := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	if !entries[0].ModTime.Equal(wantTime) {
		t.Fatalf("unexpected ModTime: got %v, want %v", entries[0].ModTime, wantTime)
	}

	dstPath := filepath.Join(tmpDir, "downloaded.tar.gz")
	if err := target.Download(ctx, "archive.tar.gz", dstPath); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	downloaded, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(downloaded, payload) {
		t.Fatalf("downloaded S3 payload mismatch: got %q", string(downloaded))
	}

	if err := target.Delete(ctx, "archive.tar.gz"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if err := target.Delete(ctx, "archive.tar.gz"); err != nil {
		t.Fatalf("Delete missing object should succeed, got: %v", err)
	}
}

func TestS3URLModesAndValidation(t *testing.T) {
	if _, err := NewS3Target(S3Options{AccessKeyID: "ak", SecretAccessKey: "sk"}); err == nil {
		t.Fatal("expected missing bucket error")
	}
	if _, err := NewS3Target(S3Options{Bucket: "b", SecretAccessKey: "sk"}); err == nil {
		t.Fatal("expected missing access_key_id error")
	}
	if _, err := NewS3Target(S3Options{Bucket: "b", AccessKeyID: "ak"}); err == nil {
		t.Fatal("expected missing secret_access_key error")
	}

	cases := []struct {
		name string
		opts S3Options
		want string
	}{
		{
			name: "aws-virtual-hosted",
			opts: S3Options{
				Region:          "eu-west-1",
				Bucket:          "my-bucket",
				Prefix:          "backups",
				AccessKeyID:     "ak",
				SecretAccessKey: "sk",
			},
			want: "https://my-bucket.s3.eu-west-1.amazonaws.com/backups/a.tar.gz",
		},
		{
			name: "aws-path-style-default-region",
			opts: S3Options{
				Bucket:          "my-bucket",
				Prefix:          "backups",
				AccessKeyID:     "ak",
				SecretAccessKey: "sk",
				ForcePathStyle:  true,
			},
			want: "https://s3.us-east-1.amazonaws.com/my-bucket/backups/a.tar.gz",
		},
		{
			name: "custom-endpoint-path-style",
			opts: S3Options{
				Endpoint:        "https://r2.example.com",
				Bucket:          "my-bucket",
				Prefix:          "backups",
				AccessKeyID:     "ak",
				SecretAccessKey: "sk",
				ForcePathStyle:  true,
			},
			want: "https://r2.example.com/my-bucket/backups/a.tar.gz",
		},
		{
			name: "custom-endpoint-virtual-hosted",
			opts: S3Options{
				Endpoint:        "https://oss.example.com",
				Bucket:          "my-bucket",
				Prefix:          "backups",
				AccessKeyID:     "ak",
				SecretAccessKey: "sk",
				ForcePathStyle:  false,
			},
			want: "https://my-bucket.oss.example.com/backups/a.tar.gz",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target, err := NewS3Target(tc.opts)
			if err != nil {
				t.Fatalf("NewS3Target error: %v", err)
			}
			got := target.objectURL("a.tar.gz").String()
			if got != tc.want {
				t.Fatalf("objectURL mismatch: got %q, want %q", got, tc.want)
			}
		})
	}
}
