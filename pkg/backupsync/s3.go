package backupsync

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const (
	defaultS3Region     = "us-east-1"
	s3UnsignedPayload   = "UNSIGNED-PAYLOAD"
	s3DefaultMaxKeys    = 1000
	s3SigningService    = "s3"
	s3CredentialSrcName = "backupsync-static"
)

type s3ListBucketResult struct {
	Contents              []s3Object `xml:"Contents"`
	IsTruncated           bool       `xml:"IsTruncated"`
	NextContinuationToken string     `xml:"NextContinuationToken"`
}

type s3Object struct {
	Key          string `xml:"Key"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int64  `xml:"Size"`
}

// S3Target implements RemoteTarget over S3-compatible object storage using AWS SigV4.
type S3Target struct {
	endpoint             *url.URL
	endpointBaseSegments []string
	endpointHasBucket    bool
	region               string
	bucket               string
	prefix               string
	prefixSegments       []string
	forcePathStyle       bool
	creds                aws.Credentials
	signer               *v4.Signer
	guard                *httpGuard
	nowFunc              func() time.Time
}

var _ RemoteTarget = (*S3Target)(nil)

// NewS3Target validates options and creates an S3-compatible remote backup target.
func NewS3Target(opts S3Options) (*S3Target, error) {
	bucket := strings.TrimSpace(opts.Bucket)
	if err := validateS3BucketName(bucket); err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	accessKeyID := strings.TrimSpace(opts.AccessKeyID)
	if accessKeyID == "" {
		return nil, errors.New("s3: access_key_id is required")
	}
	secretAccessKey := strings.TrimSpace(opts.SecretAccessKey)
	if secretAccessKey == "" {
		return nil, errors.New("s3: secret_access_key is required")
	}

	region := strings.TrimSpace(opts.Region)
	if region == "" {
		region = defaultS3Region
	}

	prefixSegments, err := parseSubPathSegments(opts.Prefix, "prefix")
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	prefix := ""
	if len(prefixSegments) > 0 {
		prefix = strings.Join(prefixSegments, "/") + "/"
	}

	var endpoint *url.URL
	endpointHasBucket := false
	rawEndpoint := strings.TrimSpace(opts.Endpoint)
	if rawEndpoint != "" {
		endpoint, err = validateRemoteHTTPURL(rawEndpoint)
		if err != nil {
			return nil, fmt.Errorf("s3: %w", err)
		}
		endpoint.RawQuery = ""
		endpoint.Fragment = ""
	} else if opts.ForcePathStyle {
		endpoint, err = validateRemoteHTTPURL(fmt.Sprintf("https://s3.%s.amazonaws.com", region))
		if err != nil {
			return nil, fmt.Errorf("s3: %w", err)
		}
	} else {
		endpoint, err = validateRemoteHTTPURL(fmt.Sprintf("https://%s.s3.%s.amazonaws.com", bucket, region))
		if err != nil {
			return nil, fmt.Errorf("s3: %w", err)
		}
		endpointHasBucket = true
	}

	guard, err := newHTTPGuard(opts.ProxyURL, opts.AllowPrivateHosts, opts.PrivateHostWhitelist, opts.HTTPClient)
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	if err := guard.validateURL(endpoint.String()); err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}

	signer := v4.NewSigner(func(o *v4.SignerOptions) {
		o.DisableURIPathEscaping = true
	})

	return &S3Target{
		endpoint:             endpoint,
		endpointBaseSegments: splitCleanPathSegments(endpoint.Path),
		endpointHasBucket:    endpointHasBucket,
		region:               region,
		bucket:               bucket,
		prefix:               prefix,
		prefixSegments:       prefixSegments,
		forcePathStyle:       opts.ForcePathStyle,
		creds: aws.Credentials{
			AccessKeyID:     accessKeyID,
			SecretAccessKey: secretAccessKey,
			Source:          s3CredentialSrcName,
		},
		signer:  signer,
		guard:   guard,
		nowFunc: time.Now,
	}, nil
}

// Provider returns the provider identifier "s3".
func (t *S3Target) Provider() string {
	return "s3"
}

// TestConnection verifies credentials and bucket access via ListObjectsV2 (max-keys=1).
func (t *S3Target) TestConnection(ctx context.Context) error {
	_, err := t.listObjectsPage(ctx, 1, "")
	if err != nil {
		return fmt.Errorf("s3 test connection: %w", err)
	}
	return nil
}

// Upload streams a local file to S3 under the configured prefix.
func (t *S3Target) Upload(ctx context.Context, localPath, remoteName string) error {
	if err := ValidateRemoteName(remoteName); err != nil {
		return err
	}
	f, size, err := openLocalFileForUpload(localPath)
	if err != nil {
		return fmt.Errorf("s3 upload: %w", err)
	}
	defer func() { _ = f.Close() }()
	return t.UploadReader(ctx, remoteName, f, size)
}

// UploadReader streams r to S3 via PUT with UNSIGNED-PAYLOAD SigV4 signing.
func (t *S3Target) UploadReader(ctx context.Context, remoteName string, r io.Reader, size int64) error {
	if err := ValidateRemoteName(remoteName); err != nil {
		return err
	}
	if r == nil {
		return errors.New("s3 upload: reader is nil")
	}
	if size < 0 {
		return fmt.Errorf("s3 upload: invalid content size %d", size)
	}

	targetURL := t.objectURL(remoteName)
	body := r
	if size == 0 {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL.String(), body)
	if err != nil {
		return fmt.Errorf("s3 upload: %w", err)
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := t.signAndDo(ctx, req, s3UnsignedPayload)
	if err != nil {
		return fmt.Errorf("s3 upload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	default:
		return formatHTTPError("s3 upload", resp.StatusCode, resp.Body)
	}
}

// List enumerates backup archive objects under the configured prefix using paginated
// ListObjectsV2 requests (capped at 10 pages / 10000 entries), sorted by ModTime desc.
func (t *S3Target) List(ctx context.Context) ([]RemoteEntry, error) {
	entries := make([]RemoteEntry, 0)
	continuationToken := ""

	for page := 0; page < maxS3ListPages; page++ {
		res, err := t.listObjectsPage(ctx, s3DefaultMaxKeys, continuationToken)
		if err != nil {
			return nil, fmt.Errorf("s3 list: %w", err)
		}
		for _, obj := range res.Contents {
			entry, ok := t.objectToEntry(obj)
			if !ok {
				continue
			}
			entries = append(entries, entry)
			if len(entries) >= maxRemoteListEntries {
				sortRemoteEntries(entries)
				return entries, nil
			}
		}
		if !res.IsTruncated || res.NextContinuationToken == "" {
			break
		}
		if res.NextContinuationToken == continuationToken {
			return nil, errors.New("s3 list: pagination repeated continuation token")
		}
		continuationToken = res.NextContinuationToken
	}

	sortRemoteEntries(entries)
	return entries, nil
}

// Download streams remoteName to dstPath via a 0600 temporary file and atomic rename.
func (t *S3Target) Download(ctx context.Context, remoteName, dstPath string) error {
	if err := ValidateRemoteName(remoteName); err != nil {
		return err
	}
	targetURL := t.objectURL(remoteName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL.String(), nil)
	if err != nil {
		return fmt.Errorf("s3 download: %w", err)
	}

	resp, err := t.signAndDo(ctx, req, sha256Hex(nil))
	if err != nil {
		return fmt.Errorf("s3 download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return formatHTTPError("s3 download", resp.StatusCode, resp.Body)
	}
	if err := writeResponseToFile(resp.Body, dstPath); err != nil {
		return fmt.Errorf("s3 download: %w", err)
	}
	return nil
}

// Delete removes remoteName from S3, treating 404 as already deleted.
func (t *S3Target) Delete(ctx context.Context, remoteName string) error {
	if err := ValidateRemoteName(remoteName); err != nil {
		return err
	}
	targetURL := t.objectURL(remoteName)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, targetURL.String(), nil)
	if err != nil {
		return fmt.Errorf("s3 delete: %w", err)
	}

	resp, err := t.signAndDo(ctx, req, sha256Hex(nil))
	if err != nil {
		return fmt.Errorf("s3 delete: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return formatHTTPError("s3 delete", resp.StatusCode, resp.Body)
	}
}

func (t *S3Target) listObjectsPage(
	ctx context.Context,
	maxKeys int,
	continuationToken string,
) (*s3ListBucketResult, error) {
	query := url.Values{}
	query.Set("list-type", "2")
	query.Set("max-keys", strconv.Itoa(maxKeys))
	if t.prefix != "" {
		query.Set("prefix", t.prefix)
	}
	if continuationToken != "" {
		query.Set("continuation-token", continuationToken)
	}

	targetURL := t.buildURL(nil, query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL.String(), nil)
	if err != nil {
		return nil, err
	}

	resp, err := t.signAndDo(ctx, req, sha256Hex(nil))
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, formatHTTPError("list objects v2", resp.StatusCode, resp.Body)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxListResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read list objects response: %w", err)
	}

	var result s3ListBucketResult
	if err := xml.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("parse list objects xml: %w", err)
	}
	return &result, nil
}

func (t *S3Target) signAndDo(ctx context.Context, req *http.Request, payloadHash string) (*http.Response, error) {
	if payloadHash == "" {
		payloadHash = sha256Hex(nil)
	}
	req.Host = req.URL.Host
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	signingTime := t.nowFunc().UTC()
	if err := t.signer.SignHTTP(
		ctx,
		t.creds,
		req,
		payloadHash,
		s3SigningService,
		t.region,
		signingTime,
	); err != nil {
		return nil, fmt.Errorf("sign s3 request: %w", err)
	}
	return t.guard.do(req)
}

func (t *S3Target) objectURL(remoteName string) *url.URL {
	segs := make([]string, 0, len(t.prefixSegments)+1)
	segs = append(segs, t.prefixSegments...)
	segs = append(segs, remoteName)
	return t.buildURL(segs, nil)
}

func (t *S3Target) buildURL(keySegments []string, query url.Values) *url.URL {
	u := cloneURL(t.endpoint)
	segs := make([]string, 0, len(t.endpointBaseSegments)+1+len(keySegments))
	segs = append(segs, t.endpointBaseSegments...)
	if t.forcePathStyle {
		segs = append(segs, t.bucket)
	} else if !t.endpointHasBucket {
		u.Host = t.bucket + "." + u.Host
	}
	segs = append(segs, keySegments...)

	if len(segs) == 0 {
		u.Path = "/"
		u.RawPath = ""
	} else {
		unescaped := "/" + strings.Join(segs, "/")
		escaped := "/" + encodePathSegments(segs)
		u.Path = unescaped
		if escaped != unescaped {
			u.RawPath = escaped
		} else {
			u.RawPath = ""
		}
	}

	if len(query) > 0 {
		u.RawQuery = query.Encode()
	} else {
		u.RawQuery = ""
	}
	return u
}

func (t *S3Target) objectToEntry(obj s3Object) (RemoteEntry, bool) {
	key := obj.Key
	if t.prefix != "" {
		if !strings.HasPrefix(key, t.prefix) {
			return RemoteEntry{}, false
		}
		key = strings.TrimPrefix(key, t.prefix)
	}
	if key == "" || strings.Contains(key, "/") {
		return RemoteEntry{}, false
	}
	if err := ValidateRemoteName(key); err != nil {
		return RemoteEntry{}, false
	}

	var modTime time.Time
	if raw := strings.TrimSpace(obj.LastModified); raw != "" {
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if parsed, err := time.Parse(layout, raw); err == nil {
				modTime = parsed.UTC()
				break
			}
		}
	}
	size := obj.Size
	if size < 0 {
		size = 0
	}

	return RemoteEntry{
		Name:    key,
		Size:    size,
		ModTime: modTime,
		ETag:    strings.Trim(strings.TrimSpace(obj.ETag), `"`),
	}, true
}

func validateS3BucketName(bucket string) error {
	if bucket == "" {
		return errors.New("bucket is required")
	}
	if strings.ContainsAny(bucket, `/\`) || strings.Contains(bucket, "..") {
		return fmt.Errorf("invalid bucket name %q", bucket)
	}
	if strings.HasPrefix(bucket, ".") || strings.HasSuffix(bucket, ".") {
		return fmt.Errorf("invalid bucket name %q", bucket)
	}
	for _, r := range bucket {
		if r <= 0x20 || r >= 0x7f {
			return fmt.Errorf("invalid bucket name %q", bucket)
		}
	}
	return nil
}
