package backupsync

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const webdavPropfindBody = `<?xml version="1.0" encoding="utf-8"?>` +
	`<propfind xmlns="DAV:"><prop>` +
	`<resourcetype/><getcontentlength/><getlastmodified/><getetag/>` +
	`</prop></propfind>`

type webdavMultistatus struct {
	Responses []webdavResponse `xml:"response"`
}

type webdavResponse struct {
	Href      string           `xml:"href"`
	PropStats []webdavPropStat `xml:"propstat"`
}

type webdavPropStat struct {
	Status string     `xml:"status"`
	Prop   webdavProp `xml:"prop"`
}

type webdavProp struct {
	ResourceType     *webdavResourceType `xml:"resourcetype"`
	GetContentLength string              `xml:"getcontentlength"`
	GetLastModified  string              `xml:"getlastmodified"`
	GetETag          string              `xml:"getetag"`
}

type webdavResourceType struct {
	Collection *struct{} `xml:"collection"`
}

// WebDAVTarget implements RemoteTarget over HTTP/HTTPS WebDAV.
type WebDAVTarget struct {
	baseURL        *url.URL
	baseSegments   []string
	remoteSegments []string
	username       string
	password       string
	guard          *httpGuard
}

var _ RemoteTarget = (*WebDAVTarget)(nil)

// NewWebDAVTarget validates options and creates a WebDAV remote backup target.
func NewWebDAVTarget(opts WebDAVOptions) (*WebDAVTarget, error) {
	baseURL, err := validateRemoteHTTPURL(opts.URL)
	if err != nil {
		return nil, fmt.Errorf("webdav: %w", err)
	}
	baseURL.RawQuery = ""
	baseURL.Fragment = ""

	remoteSegments, err := parseSubPathSegments(opts.RemoteDir, "remote_dir")
	if err != nil {
		return nil, fmt.Errorf("webdav: %w", err)
	}

	guard, err := newHTTPGuard(opts.ProxyURL, opts.AllowPrivateHosts, opts.PrivateHostWhitelist, opts.HTTPClient)
	if err != nil {
		return nil, fmt.Errorf("webdav: %w", err)
	}
	if err := guard.validateURL(baseURL.String()); err != nil {
		return nil, fmt.Errorf("webdav: %w", err)
	}

	return &WebDAVTarget{
		baseURL:        baseURL,
		baseSegments:   splitCleanPathSegments(baseURL.Path),
		remoteSegments: remoteSegments,
		username:       opts.Username,
		password:       opts.Password,
		guard:          guard,
	}, nil
}

// Provider returns the provider identifier "webdav".
func (t *WebDAVTarget) Provider() string {
	return "webdav"
}

// TestConnection checks reachability, auth, and existence of the remote directory.
func (t *WebDAVTarget) TestConnection(ctx context.Context) error {
	targetURL := t.buildURL(t.allDirSegments(), true)
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", targetURL.String(), strings.NewReader(webdavPropfindBody))
	if err != nil {
		return fmt.Errorf("webdav test connection: %w", err)
	}
	req.Header.Set("Depth", "0")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	t.setAuth(req)

	resp, err := t.guard.do(req)
	if err != nil {
		return fmt.Errorf("webdav test connection: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusMultiStatus:
		return nil
	case http.StatusNotFound:
		return fmt.Errorf("webdav remote directory %q does not exist (HTTP 404)", targetURL.Path)
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("webdav authentication failed (HTTP %d)", resp.StatusCode)
	default:
		return formatHTTPError("webdav test connection", resp.StatusCode, resp.Body)
	}
}

// Upload streams a local file to remoteName under the configured remote directory.
func (t *WebDAVTarget) Upload(ctx context.Context, localPath, remoteName string) error {
	if err := ValidateRemoteName(remoteName); err != nil {
		return err
	}
	f, size, err := openLocalFileForUpload(localPath)
	if err != nil {
		return fmt.Errorf("webdav upload: %w", err)
	}
	defer func() { _ = f.Close() }()
	return t.UploadReader(ctx, remoteName, f, size)
}

// UploadReader ensures the remote directory exists and PUTs r with ContentLength=size.
func (t *WebDAVTarget) UploadReader(ctx context.Context, remoteName string, r io.Reader, size int64) error {
	if err := ValidateRemoteName(remoteName); err != nil {
		return err
	}
	if r == nil {
		return errors.New("webdav upload: reader is nil")
	}
	if size < 0 {
		return fmt.Errorf("webdav upload: invalid content size %d", size)
	}
	if err := t.ensureDir(ctx); err != nil {
		return err
	}

	targetURL := t.fileURL(remoteName)
	body := r
	if size == 0 {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL.String(), body)
	if err != nil {
		return fmt.Errorf("webdav upload: %w", err)
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	t.setAuth(req)

	resp, err := t.guard.do(req)
	if err != nil {
		return fmt.Errorf("webdav upload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	default:
		return formatHTTPError("webdav upload", resp.StatusCode, resp.Body)
	}
}

// List enumerates backup archive files in the configured remote directory, sorted by ModTime desc.
func (t *WebDAVTarget) List(ctx context.Context) ([]RemoteEntry, error) {
	dirURL := t.buildURL(t.allDirSegments(), true)
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", dirURL.String(), strings.NewReader(webdavPropfindBody))
	if err != nil {
		return nil, fmt.Errorf("webdav list: %w", err)
	}
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	t.setAuth(req)

	resp, err := t.guard.do(req)
	if err != nil {
		return nil, fmt.Errorf("webdav list: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusMultiStatus {
		return nil, formatHTTPError("webdav list", resp.StatusCode, resp.Body)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxListResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("webdav list: read response: %w", err)
	}

	entries, err := parseWebDAVListXML(raw, dirURL.Path)
	if err != nil {
		return nil, fmt.Errorf("webdav list: %w", err)
	}
	sortRemoteEntries(entries)
	return entries, nil
}

// Download streams remoteName to dstPath via a 0600 temporary file and atomic rename.
func (t *WebDAVTarget) Download(ctx context.Context, remoteName, dstPath string) error {
	if err := ValidateRemoteName(remoteName); err != nil {
		return err
	}
	targetURL := t.fileURL(remoteName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL.String(), nil)
	if err != nil {
		return fmt.Errorf("webdav download: %w", err)
	}
	t.setAuth(req)

	resp, err := t.guard.do(req)
	if err != nil {
		return fmt.Errorf("webdav download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return formatHTTPError("webdav download", resp.StatusCode, resp.Body)
	}
	if err := writeResponseToFile(resp.Body, dstPath); err != nil {
		return fmt.Errorf("webdav download: %w", err)
	}
	return nil
}

// Delete removes remoteName, treating 404 as already deleted.
func (t *WebDAVTarget) Delete(ctx context.Context, remoteName string) error {
	if err := ValidateRemoteName(remoteName); err != nil {
		return err
	}
	targetURL := t.fileURL(remoteName)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, targetURL.String(), nil)
	if err != nil {
		return fmt.Errorf("webdav delete: %w", err)
	}
	t.setAuth(req)

	resp, err := t.guard.do(req)
	if err != nil {
		return fmt.Errorf("webdav delete: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return formatHTTPError("webdav delete", resp.StatusCode, resp.Body)
	}
}

func (t *WebDAVTarget) ensureDir(ctx context.Context) error {
	if len(t.remoteSegments) == 0 {
		return nil
	}
	current := make([]string, 0, len(t.baseSegments)+len(t.remoteSegments))
	current = append(current, t.baseSegments...)
	for _, seg := range t.remoteSegments {
		current = append(current, seg)
		dirURL := t.buildURL(current, true)
		req, err := http.NewRequestWithContext(ctx, "MKCOL", dirURL.String(), nil)
		if err != nil {
			return fmt.Errorf("webdav mkcol %q: %w", dirURL.Path, err)
		}
		t.setAuth(req)

		resp, err := t.guard.do(req)
		if err != nil {
			return fmt.Errorf("webdav mkcol %q: %w", dirURL.Path, err)
		}
		statusCode := resp.StatusCode
		var errOut error
		switch statusCode {
		case http.StatusOK, http.StatusCreated, http.StatusNoContent,
			http.StatusMethodNotAllowed, http.StatusMovedPermanently:
		default:
			errOut = formatHTTPError(fmt.Sprintf("webdav mkcol %q", dirURL.Path), statusCode, resp.Body)
		}
		_ = resp.Body.Close()
		if errOut != nil {
			return errOut
		}
	}
	return nil
}

func (t *WebDAVTarget) allDirSegments() []string {
	segs := make([]string, 0, len(t.baseSegments)+len(t.remoteSegments))
	segs = append(segs, t.baseSegments...)
	segs = append(segs, t.remoteSegments...)
	return segs
}

func (t *WebDAVTarget) fileURL(remoteName string) *url.URL {
	segs := make([]string, 0, len(t.baseSegments)+len(t.remoteSegments)+1)
	segs = append(segs, t.baseSegments...)
	segs = append(segs, t.remoteSegments...)
	segs = append(segs, remoteName)
	return t.buildURL(segs, false)
}

func (t *WebDAVTarget) buildURL(segments []string, trailingSlash bool) *url.URL {
	u := cloneURL(t.baseURL)
	if len(segments) == 0 {
		u.Path = "/"
		u.RawPath = ""
		return u
	}
	unescaped := "/" + strings.Join(segments, "/")
	escaped := "/" + encodePathSegments(segments)
	if trailingSlash {
		unescaped += "/"
		escaped += "/"
	}
	u.Path = unescaped
	if escaped != unescaped {
		u.RawPath = escaped
	} else {
		u.RawPath = ""
	}
	return u
}

func (t *WebDAVTarget) setAuth(req *http.Request) {
	if t.username != "" || t.password != "" {
		req.SetBasicAuth(t.username, t.password)
	}
}

func parseWebDAVListXML(data []byte, dirPath string) ([]RemoteEntry, error) {
	var ms webdavMultistatus
	if err := xml.Unmarshal(data, &ms); err != nil {
		return nil, fmt.Errorf("parse multistatus xml: %w", err)
	}

	normalizedDir := strings.TrimSuffix(path.Clean("/"+strings.TrimLeft(dirPath, "/")), "/")
	entries := make([]RemoteEntry, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		prop, ok := selectWebDAVOKProp(r.PropStats)
		if !ok {
			continue
		}
		if prop.ResourceType != nil && prop.ResourceType.Collection != nil {
			continue
		}

		parsedHref, err := url.Parse(strings.TrimSpace(r.Href))
		if err != nil || parsedHref.Path == "" {
			continue
		}
		if strings.HasSuffix(parsedHref.Path, "/") {
			continue
		}

		cleanedHref := strings.TrimSuffix(path.Clean("/"+strings.TrimLeft(parsedHref.Path, "/")), "/")
		if cleanedHref == "" || cleanedHref == normalizedDir {
			continue
		}
		name := path.Base(cleanedHref)
		if err := ValidateRemoteName(name); err != nil {
			continue
		}

		var size int64
		if rawSize := strings.TrimSpace(prop.GetContentLength); rawSize != "" {
			if n, err := strconv.ParseInt(rawSize, 10, 64); err == nil && n >= 0 {
				size = n
			}
		}

		modTime := parseWebDAVTime(prop.GetLastModified)
		etag := strings.Trim(strings.TrimSpace(prop.GetETag), `"`)
		entries = append(entries, RemoteEntry{
			Name:    name,
			Size:    size,
			ModTime: modTime,
			ETag:    etag,
		})
		if len(entries) >= maxRemoteListEntries {
			break
		}
	}
	return entries, nil
}

func selectWebDAVOKProp(stats []webdavPropStat) (webdavProp, bool) {
	var fallback *webdavProp
	for i := range stats {
		status := strings.TrimSpace(stats[i].Status)
		if status == "" {
			if fallback == nil {
				fallback = &stats[i].Prop
			}
			continue
		}
		if strings.Contains(status, " 200 ") || strings.HasSuffix(status, " 200") {
			return stats[i].Prop, true
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return webdavProp{}, false
}

func parseWebDAVTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if t, err := http.ParseTime(raw); err == nil {
		return t.UTC()
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
