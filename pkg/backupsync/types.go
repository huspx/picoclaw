package backupsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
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

type plaintextDirectHTTPKey struct{}

type httpGuard struct {
	client            *http.Client
	whitelist         *utils.PrivateHostWhitelist
	allowPrivateHosts func() bool
	isCustomClient    bool
	proxyURL          string
}

type plaintextHTTPGuardRoundTripper struct {
	base  http.RoundTripper
	guard *httpGuard
}

func (rt *plaintextHTTPGuardRoundTripper) Unwrap() http.RoundTripper {
	if rt == nil {
		return nil
	}
	return rt.base
}

func (rt *plaintextHTTPGuardRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt == nil || rt.base == nil {
		return nil, errors.New("nil base round tripper")
	}
	if req == nil || req.URL == nil {
		return rt.base.RoundTrip(req)
	}
	if strings.EqualFold(req.URL.Scheme, "http") {
		if rt.guard != nil && rt.guard.usesProxy(req.URL) {
			if err := rt.guard.validatePlaintextHTTPURL(req.Context(), req.URL); err != nil {
				return nil, err
			}
			// Mark false so the proxy first-hop dial is not rejected as a direct plaintext dial.
			req = req.WithContext(context.WithValue(req.Context(), plaintextDirectHTTPKey{}, false))
			return rt.base.RoundTrip(req)
		}
		req = req.WithContext(context.WithValue(req.Context(), plaintextDirectHTTPKey{}, true))
		return rt.base.RoundTrip(req)
	}
	req = req.WithContext(context.WithValue(req.Context(), plaintextDirectHTTPKey{}, false))
	return rt.base.RoundTrip(req)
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

	var guard *httpGuard
	if customClient != nil {
		// Shallow-copy the client so wrapping CheckRedirect never mutates the caller's instance.
		cp := *customClient
		guard = &httpGuard{
			client:    &cp,
			whitelist: whitelist,
			allowPrivateHosts: func() bool {
				return true
			},
			isCustomClient: true,
			proxyURL:       strings.TrimSpace(proxyURL),
		}
	} else {
		allowFn := func() bool {
			return allowPrivateHosts
		}
		trimmedProxy := strings.TrimSpace(proxyURL)
		client, err := utils.CreateSafeHTTPClient(utils.SafeHTTPClientOptions{
			ProxyURL:             trimmedProxy,
			Timeout:              0,
			PrivateHostWhitelist: privateHostWhitelist,
			AllowPrivateHosts:    allowFn,
			MaxRedirects:         defaultMaxRedirects,
		})
		if err != nil {
			return nil, err
		}
		setResponseHeaderTimeout(client.Transport, defaultResponseHeaderTimeout)
		guard = &httpGuard{
			client:            client,
			whitelist:         whitelist,
			allowPrivateHosts: allowFn,
			isCustomClient:    false,
			proxyURL:          trimmedProxy,
		}
		if tr := unwrapTransport(client.Transport); tr != nil {
			baseDial := tr.DialContext
			if baseDial == nil {
				dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
				baseDial = dialer.DialContext
			}
			tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if isPlaintextDirectHTTP(ctx) {
					return dialPrivateOnly(ctx, baseDial, network, address)
				}
				return baseDial(ctx, network, address)
			}
		}
		client.Transport = &plaintextHTTPGuardRoundTripper{
			base:  client.Transport,
			guard: guard,
		}
	}

	prevCheckRedirect := guard.client.CheckRedirect
	guard.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req != nil && req.URL != nil {
			if strings.EqualFold(req.URL.Scheme, "http") {
				for _, prev := range via {
					if prev != nil && prev.URL != nil && strings.EqualFold(prev.URL.Scheme, "https") {
						return errors.New("refusing redirect downgrade from https to http")
					}
				}
				if err := guard.validatePlaintextHTTPURL(req.Context(), req.URL); err != nil {
					return fmt.Errorf("redirect target rejected: %w", err)
				}
			}
		}
		if prevCheckRedirect != nil {
			return prevCheckRedirect(req, via)
		}
		if len(via) >= defaultMaxRedirects {
			return fmt.Errorf("stopped after %d redirects", defaultMaxRedirects)
		}
		return nil
	}

	return guard, nil
}

func unwrapTransport(rt http.RoundTripper) *http.Transport {
	for rt != nil {
		if tr, ok := rt.(*http.Transport); ok {
			return tr
		}
		u, ok := rt.(interface{ Unwrap() http.RoundTripper })
		if !ok {
			return nil
		}
		next := u.Unwrap()
		if next == rt {
			return nil
		}
		rt = next
	}
	return nil
}

func setResponseHeaderTimeout(rt http.RoundTripper, timeout time.Duration) {
	if tr := unwrapTransport(rt); tr != nil {
		tr.ResponseHeaderTimeout = timeout
	}
}

func isPlaintextDirectHTTP(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(plaintextDirectHTTPKey{}).(bool)
	return ok && v
}

func normalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	return strings.TrimSuffix(h, ".")
}

func isExplicitPrivateDomain(host string) bool {
	h := normalizeHost(host)
	if h == "localhost" {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

func (g *httpGuard) usesProxy(parsed *url.URL) bool {
	if g == nil || parsed == nil {
		return false
	}
	if strings.TrimSpace(g.proxyURL) != "" {
		return true
	}
	if g.client == nil {
		return false
	}
	tr := unwrapTransport(g.client.Transport)
	if tr == nil || tr.Proxy == nil {
		return false
	}
	proxyURL, err := tr.Proxy(&http.Request{URL: parsed})
	if err != nil {
		// Fail closed when proxy resolution fails.
		return true
	}
	return proxyURL != nil
}

func (g *httpGuard) validatePlaintextHTTPURL(ctx context.Context, parsed *url.URL) error {
	if parsed == nil || !strings.EqualFold(parsed.Scheme, "http") {
		return nil
	}
	host := normalizeHost(parsed.Hostname())
	if host == "" {
		return errors.New("remote URL is missing host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !utils.IsPrivateOrRestrictedIP(ip) {
			return fmt.Errorf("refusing plaintext HTTP to public IP %s", ip.String())
		}
		return nil
	}
	if g.isCustomClient {
		return nil
	}
	if g.usesProxy(parsed) {
		if isExplicitPrivateDomain(host) {
			return nil
		}
		return fmt.Errorf(
			"refusing plaintext HTTP to %q via proxy: only private IPs or local domains are allowed",
			host,
		)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ipAddrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve plaintext HTTP host %s: %w", host, err)
	}
	if len(ipAddrs) == 0 {
		return fmt.Errorf("resolve plaintext HTTP host %s: no addresses returned", host)
	}
	for _, ipAddr := range ipAddrs {
		if !utils.IsPrivateOrRestrictedIP(ipAddr.IP) {
			return fmt.Errorf(
				"refusing plaintext HTTP to %s: resolved to public IP %s",
				host,
				ipAddr.IP.String(),
			)
		}
	}
	return nil
}

func dialPrivateOnly(
	ctx context.Context,
	baseDial func(context.Context, string, string) (net.Conn, error),
	network, address string,
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid target address %q: %w", address, err)
	}
	host = normalizeHost(host)
	if host == "" {
		return nil, errors.New("empty target host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !utils.IsPrivateOrRestrictedIP(ip) {
			return nil, fmt.Errorf("refusing plaintext HTTP to public IP %s", ip.String())
		}
		return baseDial(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	ipAddrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve plaintext HTTP host %s: %w", host, err)
	}
	if len(ipAddrs) == 0 {
		return nil, fmt.Errorf("resolve plaintext HTTP host %s: no addresses returned", host)
	}
	for _, ipAddr := range ipAddrs {
		if !utils.IsPrivateOrRestrictedIP(ipAddr.IP) {
			return nil, fmt.Errorf(
				"refusing plaintext HTTP to %s: resolved to public IP %s",
				host,
				ipAddr.IP.String(),
			)
		}
	}
	var lastErr error
	for _, ipAddr := range ipAddrs {
		conn, dialErr := baseDial(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("failed connecting to private addresses for %s", host)
}

func (g *httpGuard) validateURL(rawURL string) error {
	return g.validateURLWithContext(context.Background(), rawURL)
}

func (g *httpGuard) validateURLWithContext(ctx context.Context, rawURL string) error {
	parsed, err := validateRemoteHTTPURL(rawURL)
	if err != nil {
		return err
	}
	if strings.EqualFold(parsed.Scheme, "http") {
		if err := g.validatePlaintextHTTPURL(ctx, parsed); err != nil {
			return err
		}
	}
	return utils.ValidateSafeHTTPURL(parsed.String(), g.whitelist, g.allowPrivateHosts)
}

func (g *httpGuard) do(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("request or URL is nil")
	}
	if err := g.validateURLWithContext(req.Context(), req.URL.String()); err != nil {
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
