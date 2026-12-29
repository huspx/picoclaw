package backupsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/utils"
)

const (
	defaultResponseHeaderTimeout = 30 * time.Second
	defaultMaxRedirects          = 5
	maxErrorBodyBytes            = 4096
	maxListResponseBytes         = 10 << 20
	maxRemoteListEntries         = 10000
	maxS3ListPages               = 10
)

var safeRemoteNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// RemoteEntry describes a single backup archive stored on a remote target.
type RemoteEntry struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	ETag    string    `json:"etag,omitempty"`
}

// RemoteTarget defines the unified interface for remote backup storage backends.
type RemoteTarget interface {
	Provider() string
	TestConnection(ctx context.Context) error
	Upload(ctx context.Context, localPath, remoteName string) error
	UploadReader(ctx context.Context, remoteName string, r io.Reader, size int64) error
	List(ctx context.Context) ([]RemoteEntry, error)
	Download(ctx context.Context, remoteName, dstPath string) error
	Delete(ctx context.Context, remoteName string) error
}

// WebDAVOptions configures a WebDAV remote backup target.
type WebDAVOptions struct {
	URL                  string
	Username             string
	Password             string
	RemoteDir            string
	AllowPrivateHosts    bool
	PrivateHostWhitelist []string
	ProxyURL             string
	HTTPClient           *http.Client
}

// S3Options configures an S3-compatible remote backup target.
type S3Options struct {
	Endpoint             string
	Region               string
	Bucket               string
	Prefix               string
	AccessKeyID          string
	SecretAccessKey      string
	ForcePathStyle       bool
	AllowPrivateHosts    bool
	PrivateHostWhitelist []string
	ProxyURL             string
	HTTPClient           *http.Client
}

// ValidateRemoteName checks that name is a safe single archive filename without
// path separators, parent-directory traversal, whitespace, or control chars.
func ValidateRemoteName(name string) error {
	if name == "" {
		return errors.New("remote name is empty")
	}
	if name == "." || strings.Contains(name, "..") {
		return fmt.Errorf("invalid remote name %q: traversal sequence not allowed", name)
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("invalid remote name %q: path separator not allowed", name)
	}
	if !safeRemoteNamePattern.MatchString(name) {
		return fmt.Errorf("invalid remote name %q: only [A-Za-z0-9._-] characters are allowed", name)
	}
	return nil
}

type httpGuard struct {
	client            *http.Client
	whitelist         *utils.PrivateHostWhitelist
	allowPrivateHosts func() bool
}

func newHTTPGuard(
	proxyURL string,
	allowPrivateHosts bool,
	privateHostWhitelist []string,
	customClient *http.Client,
) (*httpGuard, error) {
	whitelist, err := utils.NewPrivateHostWhitelist(privateHostWhitelist)
	if err != nil {
		return nil, fmt.Errorf("invalid private host whitelist: %w", err)
	}

	if customClient != nil {
		return &httpGuard{
			client:    customClient,
			whitelist: whitelist,
			allowPrivateHosts: func() bool {
				return true
			},
		}, nil
	}

	allowFn := func() bool {
		return allowPrivateHosts
	}
	client, err := utils.CreateSafeHTTPClient(utils.SafeHTTPClientOptions{
		ProxyURL:             strings.TrimSpace(proxyURL),
		Timeout:              0,
		PrivateHostWhitelist: privateHostWhitelist,
		AllowPrivateHosts:    allowFn,
		MaxRedirects:         defaultMaxRedirects,
	})
	if err != nil {
		return nil, err
	}
	setResponseHeaderTimeout(client.Transport, defaultResponseHeaderTimeout)

	return &httpGuard{
		client:            client,
		whitelist:         whitelist,
		allowPrivateHosts: allowFn,
	}, nil
}

func setResponseHeaderTimeout(rt http.RoundTripper, timeout time.Duration) {
	for rt != nil {
		if tr, ok := rt.(*http.Transport); ok {
			tr.ResponseHeaderTimeout = timeout
			return
		}
		u, ok := rt.(interface{ Unwrap() http.RoundTripper })
		if !ok {
			return
		}
		next := u.Unwrap()
		if next == rt {
			return
		}
		rt = next
	}
}

func (g *httpGuard) validateURL(rawURL string) error {
	parsed, err := validateRemoteHTTPURL(rawURL)
	if err != nil {
		return err
	}
	return utils.ValidateSafeHTTPURL(parsed.String(), g.whitelist, g.allowPrivateHosts)
}

func (g *httpGuard) do(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("request or URL is nil")
	}
	if err := g.validateURL(req.URL.String()); err != nil {
		return nil, err
	}
	utils.AllowConfiguredProxyFirstHop(req, g.client.Transport)
	return g.client.Do(req)
}

func validateRemoteHTTPURL(rawURL string) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("remote URL is empty")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid remote URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme %q: only http/https are allowed", parsed.Scheme)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return nil, errors.New("remote URL is missing host")
	}
	if parsed.User != nil {
		return nil, errors.New("remote URL must not contain embedded credentials")
	}
	parsed.Scheme = scheme
	parsed.Fragment = ""
	return parsed, nil
}

func cloneURL(src *url.URL) *url.URL {
	if src == nil {
		return nil
	}
	cp := *src
	if src.User != nil {
		u := *src.User
		cp.User = &u
	}
	return &cp
}

func parseSubPathSegments(raw, label string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if strings.ContainsRune(raw, '\\') {
		return nil, fmt.Errorf("invalid %s %q: backslash not allowed", label, raw)
	}
	parts := strings.Split(raw, "/")
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return nil, fmt.Errorf("invalid %s %q: parent traversal not allowed", label, raw)
		}
		segments = append(segments, part)
	}
	return segments, nil
}

func splitCleanPathSegments(rawPath string) []string {
	parts := strings.Split(rawPath, "/")
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		segments = append(segments, part)
	}
	return segments
}

func encodePathSegments(segments []string) string {
	encoded := make([]string, len(segments))
	for i, seg := range segments {
		encoded[i] = url.PathEscape(seg)
	}
	return strings.Join(encoded, "/")
}

func openLocalFileForUpload(localPath string) (*os.File, int64, error) {
	localPath = strings.TrimSpace(localPath)
	if localPath == "" {
		return nil, 0, errors.New("local path is empty")
	}
	f, err := os.Open(localPath)
	if err != nil {
		return nil, 0, fmt.Errorf("open local file: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("stat local file: %w", err)
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, 0, fmt.Errorf("local path %q is a directory", localPath)
	}
	return f, info.Size(), nil
}

func writeResponseToFile(r io.Reader, dstPath string) error {
	dstPath = strings.TrimSpace(dstPath)
	if dstPath == "" {
		return errors.New("destination path is empty")
	}
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".backupsync-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set temp file mode: %w", err)
	}
	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return fmt.Errorf("rename temp file to destination: %w", err)
	}
	cleanup = false
	return nil
}

func readLimitedBody(r io.Reader, limit int64) string {
	if r == nil || limit <= 0 {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(r, limit))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func sortRemoteEntries(entries []RemoteEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].ModTime.Equal(entries[j].ModTime) {
			return entries[i].ModTime.After(entries[j].ModTime)
		}
		return entries[i].Name < entries[j].Name
	})
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func formatHTTPError(op string, statusCode int, body io.Reader) error {
	msg := readLimitedBody(body, maxErrorBodyBytes)
	if msg == "" {
		return fmt.Errorf("%s failed: HTTP %d", op, statusCode)
	}
	return fmt.Errorf("%s failed: HTTP %d: %s", op, statusCode, msg)
}
