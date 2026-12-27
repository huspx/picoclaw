package integrationtools

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/imagegen"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/media"
	fstools "github.com/sipeed/picoclaw/pkg/tools/fs"
	"github.com/sipeed/picoclaw/pkg/utils"
)

const (
	generateImageDownloadTimeout     = 120 * time.Second
	generateImagePromptTimeout       = 20 * time.Second
	generateImagePromptNotifyTimeout = 10 * time.Second
	generateImagePromptMaxRunes      = 2000
	generateImageMaxCount            = 4
)

// GenerateImageTool generates images from a text prompt through the configured
// provider, stores them in the workspace media cache, and sends them to the
// active chat.
type GenerateImageTool struct {
	workspace           string
	maxFileSize         int
	mediaStore          media.MediaStore
	channelGate         func(channel string) error
	provider            imagegen.Provider
	promptRefiner       func(ctx context.Context, prompt string) (string, error)
	promptNotifier      func(ctx context.Context, channel, chatID, content string) error
	client              *http.Client
	downloadWait        time.Duration
	restrictToWorkspace bool
	allowReadPaths      []*regexp.Regexp
}

// NewGenerateImageTool creates the image generation tool. The HTTP client is
// shared by downloads so proxy and SSRF settings stay consistent.
func NewGenerateImageTool(
	workspace string,
	maxFileSize int,
	store media.MediaStore,
	proxy string,
	provider imagegen.Provider,
) (*GenerateImageTool, error) {
	if maxFileSize <= 0 {
		maxFileSize = config.DefaultMaxMediaSize
	}
	client, err := utils.CreateSafeHTTPClient(utils.SafeHTTPClientOptions{
		ProxyURL:     proxy,
		Timeout:      generateImageDownloadTimeout,
		MaxRedirects: 5,
	})
	if err != nil {
		return nil, fmt.Errorf("generate_image: create HTTP client: %w", err)
	}
	return &GenerateImageTool{
		workspace:           workspace,
		maxFileSize:         maxFileSize,
		mediaStore:          store,
		provider:            provider,
		client:              client,
		downloadWait:        generateImageDownloadTimeout,
		restrictToWorkspace: true,
	}, nil
}

func (t *GenerateImageTool) Name() string { return "generate_image" }

func (t *GenerateImageTool) Description() string {
	return "Generate or edit images and send them as the reply. " +
		"Use this tool when the user asks you to draw, paint, generate, or edit an image. " +
		"When image is provided, edit that reference image according to prompt instead of generating from text alone. " +
		"The generated images are the entire reply; do not also send a separate text reply. " +
		"Pass the user's request as prompt (even if brief); the tool asks a text model to resolve " +
		"unfamiliar entities and expand it into a detailed visual prompt before generation. " +
		"aspect_ratio defaults to 1:1, count defaults to 1 (max 4)."
}

func (t *GenerateImageTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"prompt": map[string]any{
				"type":        "string",
				"description": "Text prompt describing the image to generate.",
			},
			"aspect_ratio": map[string]any{
				"type":        "string",
				"enum":        []string{"1:1", "9:16", "16:9", "4:3", "3:4", "2:3", "3:2"},
				"description": "Output aspect ratio; defaults to 1:1.",
			},
			"count": map[string]any{
				"type":        "integer",
				"minimum":     1,
				"maximum":     generateImageMaxCount,
				"description": "Number of images to generate (1-4); defaults to 1.",
			},
			"quality": map[string]any{
				"type":        "string",
				"enum":        []string{"normal", "highres", "midres", "lowres"},
				"description": "Generation quality; defaults to normal.",
			},
			"image": map[string]any{
				"type": "string",
				"description": "Optional reference image for image-to-image editing: " +
					"a media:// reference, workspace-local image path, or public http(s) URL. " +
					"When set, generate_image edits the image instead of generating from text alone.",
			},
		},
		"required":             []string{"prompt"},
		"additionalProperties": false,
	}
}

func (t *GenerateImageTool) SetMediaStore(store media.MediaStore) {
	t.mediaStore = store
}

// SetChannelGate installs the trusted per-channel media capability check.
func (t *GenerateImageTool) SetChannelGate(gate func(channel string) error) {
	t.channelGate = gate
}

// SetPromptRefiner injects the host's fast text-model call that expands a
// short user request into a detailed image prompt. It is optional in tests;
// the agent runtime always installs it.
func (t *GenerateImageTool) SetPromptRefiner(
	refiner func(ctx context.Context, prompt string) (string, error),
) {
	t.promptRefiner = refiner
}

// SetPromptNotifier installs the host callback used to send the image prompt
// back to the originating chat before calling the image generation provider.
func (t *GenerateImageTool) SetPromptNotifier(
	notifier func(ctx context.Context, channel, chatID, content string) error,
) {
	t.promptNotifier = notifier
}

// SetReadPathPolicy configures local reference-image access for image editing,
// mirroring send_image: relative paths resolve from workspace and, when
// restrict is true, paths outside the workspace are rejected unless covered by
// allowPaths (the inbound media temp directory is included by the agent).
func (t *GenerateImageTool) SetReadPathPolicy(restrict bool, allowPaths []*regexp.Regexp) {
	t.restrictToWorkspace = restrict
	t.allowReadPaths = allowPaths
}

func (t *GenerateImageTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	if t.provider == nil {
		return ErrorResult("image generation provider is not configured")
	}
	if t.mediaStore == nil {
		return ErrorResult("media store is not configured")
	}
	if strings.TrimSpace(t.workspace) == "" {
		return ErrorResult("workspace is not configured")
	}
	channel := ToolChannel(ctx)
	chatID := ToolChatID(ctx)
	if channel == "" || chatID == "" {
		return ErrorResult("image generation is unavailable without an active channel and chat")
	}
	if t.channelGate == nil {
		return ErrorResult("image channel authorization is not configured")
	}
	if err := t.channelGate(channel); err != nil {
		return ErrorResult(err.Error()).WithError(err)
	}

	prompt := strings.TrimSpace(stringArg(args, "prompt"))
	if prompt == "" {
		return ErrorResult("prompt is required")
	}
	aspectRatio := strings.TrimSpace(stringArg(args, "aspect_ratio"))
	if aspectRatio == "" {
		aspectRatio = "1:1"
	}
	if _, ok := generateImageRatios[aspectRatio]; !ok {
		return ErrorResult("aspect_ratio must be one of 1:1, 9:16, 16:9, 4:3, 3:4, 2:3, 3:2")
	}
	count := 1
	if _, exists := args["count"]; exists {
		value, err := getInt64Arg(args, "count", 1)
		if err != nil {
			return ErrorResult("count must be an integer")
		}
		if value < 1 || value > generateImageMaxCount {
			return ErrorResult("count must be between 1 and 4")
		}
		count = int(value)
	}
	quality := strings.TrimSpace(stringArg(args, "quality"))
	if quality == "" {
		quality = "normal"
	}
	if _, ok := generateImageQualities[quality]; !ok {
		return ErrorResult("quality must be one of normal, highres, midres, lowres")
	}

	imageInput := strings.TrimSpace(stringArg(args, "image"))
	var (
		editProvider imagegen.EditProvider
		reference    imagegen.ImageInput
	)
	if imageInput != "" {
		var ok bool
		editProvider, ok = t.provider.(imagegen.EditProvider)
		if !ok {
			return ErrorResult("configured image provider does not support image editing")
		}
		var err error
		reference, err = t.loadReferenceImage(ctx, imageInput)
		if err != nil {
			return ErrorResult(err.Error()).WithError(err)
		}
	}

	effectivePrompt := t.refinePrompt(ctx, prompt)
	t.notifyPrompt(ctx, channel, chatID, effectivePrompt, imageInput != "")
	var (
		refs []string
		err  error
	)
	if imageInput != "" {
		refs, err = editProvider.Edit(ctx, imagegen.EditRequest{
			Prompt:      effectivePrompt,
			Images:      []imagegen.ImageInput{reference},
			Count:       count,
			AspectRatio: aspectRatio,
			Quality:     quality,
		})
	} else {
		refs, err = t.provider.Generate(ctx, imagegen.Request{
			Prompt:      effectivePrompt,
			Count:       count,
			AspectRatio: aspectRatio,
			Quality:     quality,
		})
	}
	if err != nil {
		return ErrorResult(err.Error()).WithError(err)
	}
	if len(refs) == 0 {
		return ErrorResult("image generation returned no images")
	}

	dir := media.WorkspaceMediaDir(t.workspace)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ErrorResult(fmt.Sprintf("create media directory: %v", err)).WithError(err)
	}

	scope := fmt.Sprintf("tool:generate_image:%s:%s", channel, chatID)
	var stored []string
	var lastErr error
	for _, ref := range refs {
		path, contentType, err := t.materializeImage(ctx, ref, dir)
		if err != nil {
			lastErr = err
			logger.WarnCF("generate-image", "failed to materialize generated image", map[string]any{
				"error": err.Error(),
			})
			continue
		}
		displayName := imageDisplayName("", contentType)
		mediaRef, err := t.mediaStore.Store(path, media.MediaMeta{
			Filename:      displayName,
			ContentType:   contentType,
			Source:        "tool:generate_image",
			CleanupPolicy: media.CleanupPolicyDeleteOnCleanup,
		}, scope)
		if err != nil {
			_ = os.Remove(path)
			lastErr = err
			continue
		}
		stored = append(stored, mediaRef)
	}
	if len(stored) == 0 {
		if lastErr == nil {
			lastErr = errors.New("no generated image could be stored")
		}
		return ErrorResult(fmt.Sprintf("failed to send generated image: %v", lastErr)).WithError(lastErr)
	}
	return &ToolResult{
		ForLLM:          "Image generated and sent",
		Media:           stored,
		ResponseHandled: true,
	}
}

var generateImageRatios = map[string]struct{}{
	"1:1": {}, "9:16": {}, "16:9": {}, "4:3": {}, "3:4": {}, "2:3": {}, "3:2": {},
}

var generateImageQualities = map[string]struct{}{
	"normal": {}, "highres": {}, "midres": {}, "lowres": {},
}

func (t *GenerateImageTool) refinePrompt(ctx context.Context, prompt string) string {
	if t.promptRefiner == nil {
		return prompt
	}
	refineCtx, cancel := context.WithTimeout(ctx, generateImagePromptTimeout)
	defer cancel()
	refined, err := t.promptRefiner(refineCtx, prompt)
	if err != nil {
		logger.WarnCF("generate-image", "image prompt refinement failed; using original prompt", map[string]any{
			"error": err.Error(),
		})
		return prompt
	}
	refined = normalizeImagePrompt(refined)
	if refined == "" {
		return prompt
	}
	return refined
}

func (t *GenerateImageTool) notifyPrompt(
	ctx context.Context,
	channel, chatID, prompt string,
	editing bool,
) {
	if t.promptNotifier == nil || strings.TrimSpace(channel) == "" ||
		strings.TrimSpace(chatID) == "" || strings.TrimSpace(prompt) == "" {
		return
	}
	notifyCtx, cancel := context.WithTimeout(ctx, generateImagePromptNotifyTimeout)
	defer cancel()
	label := "正在生成图片，提示词：\n"
	if editing {
		label = "正在编辑图片，提示词：\n"
	}
	content := label + prompt
	if err := t.promptNotifier(notifyCtx, channel, chatID, content); err != nil {
		logger.WarnCF("generate-image", "failed to send image prompt preview", map[string]any{
			"channel": channel,
			"chat_id": chatID,
			"error":   err.Error(),
		})
	}
}

func normalizeImagePrompt(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return ""
	}
	prompt = strings.Join(strings.Fields(prompt), " ")
	prompt = strings.Trim(prompt, "\"'`“”‘’")
	runes := []rune(prompt)
	if len(runes) > generateImagePromptMaxRunes {
		prompt = string(runes[:generateImagePromptMaxRunes])
	}
	return strings.TrimSpace(prompt)
}

func (t *GenerateImageTool) materializeImage(ctx context.Context, ref, dir string) (string, string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", errors.New("empty image reference")
	}
	if strings.HasPrefix(strings.ToLower(ref), "data:") {
		body, contentType, err := decodeImageDataURI(ref)
		if err != nil {
			return "", "", err
		}
		return t.writeImageFile(body, contentType, dir)
	}
	return t.downloadGeneratedImage(ctx, ref, dir)
}

func decodeImageDataURI(raw string) ([]byte, string, error) {
	comma := strings.IndexByte(raw, ',')
	if comma < 0 {
		return nil, "", errors.New("invalid image data URI")
	}
	meta := raw[len("data:"):comma]
	payload := raw[comma+1:]
	contentType := strings.TrimSpace(strings.Split(meta, ";")[0])
	if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		return nil, "", errors.New("data URI is not an image")
	}
	var (
		body []byte
		err  error
	)
	if strings.Contains(strings.ToLower(meta), ";base64") {
		body, err = base64.StdEncoding.DecodeString(payload)
	} else {
		body = []byte(payload)
	}
	if err != nil {
		return nil, "", fmt.Errorf("decode image data URI: %w", err)
	}
	return body, contentType, nil
}

func (t *GenerateImageTool) downloadGeneratedImage(ctx context.Context, rawURL, dir string) (string, string, error) {
	if err := utils.ValidateSafeHTTPURL(rawURL, nil, nil); err != nil {
		return "", "", fmt.Errorf("rejected image URL: %w", err)
	}
	downloadCtx, cancel := context.WithTimeout(ctx, t.downloadWait)
	defer cancel()
	req, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", fmt.Errorf("create image request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "image/*,*/*;q=0.8")
	utils.AllowConfiguredProxyFirstHop(req, t.client.Transport)

	resp, err := t.client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("download generated image: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("image download returned status %d", resp.StatusCode)
	}
	limit := int64(t.maxFileSize)
	if limit <= 0 {
		limit = config.DefaultMaxMediaSize
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", "", fmt.Errorf("read generated image: %w", err)
	}
	if int64(len(body)) > limit {
		return "", "", fmt.Errorf("image exceeds %d bytes", limit)
	}
	contentType := detectImageMIME(body)
	if contentType == "" {
		return "", "", errors.New("downloaded content is not a supported image")
	}
	return t.writeImageFile(body, contentType, dir)
}

func (t *GenerateImageTool) writeImageFile(body []byte, contentType, dir string) (string, string, error) {
	limit := int64(t.maxFileSize)
	if limit <= 0 {
		limit = config.DefaultMaxMediaSize
	}
	if int64(len(body)) > limit {
		return "", "", fmt.Errorf("image exceeds %d bytes", limit)
	}
	detected := detectImageMIME(body)
	if detected == "" {
		return "", "", errors.New("generated content is not a supported image")
	}
	contentType = detected
	dims, err := media.InspectImageBytes(body)
	if err != nil {
		return "", "", fmt.Errorf("invalid image: %w", err)
	}
	if err := media.ValidateImageDimensions(dims, media.MaxImagePixels); err != nil {
		return "", "", fmt.Errorf("rejected image: %w", err)
	}
	path := filepath.Join(dir, media.GeneratedImageCachePrefix+uuid.NewString()+imageExtension(contentType))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", "", fmt.Errorf("create image cache file: %w", err)
	}
	if _, err := file.Write(body); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", "", fmt.Errorf("write image cache file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", "", fmt.Errorf("close image cache file: %w", err)
	}
	return path, contentType, nil
}

const generateImageReferenceTimeout = 30 * time.Second

// loadReferenceImage reads and validates a single reference image for editing.
// Only media:// references, workspace-visible local paths, and public http(s)
// URLs are accepted; other schemes are rejected.
func (t *GenerateImageTool) loadReferenceImage(ctx context.Context, raw string) (imagegen.ImageInput, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return imagegen.ImageInput{}, errors.New("image is empty")
	}
	limit := int64(t.maxFileSize)
	if limit <= 0 {
		limit = config.DefaultMaxMediaSize
	}

	var (
		data     []byte
		filename string
	)
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "media://"):
		if t.mediaStore == nil {
			return imagegen.ImageInput{}, errors.New("media store is not configured")
		}
		localPath, _, err := t.mediaStore.ResolveWithMeta(raw)
		if err != nil {
			return imagegen.ImageInput{}, fmt.Errorf("resolve media reference: %w", err)
		}
		body, err := readReferenceFile(localPath, limit)
		if err != nil {
			return imagegen.ImageInput{}, err
		}
		data = body
		filename = filepath.Base(localPath)
	case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
		if len(raw) > 8192 {
			return imagegen.ImageInput{}, errors.New("image URL exceeds 8192 characters")
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			return imagegen.ImageInput{}, fmt.Errorf("invalid image URL: %w", err)
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return imagegen.ImageInput{}, errors.New("image URL must use http or https")
		}
		if parsed.Host == "" {
			return imagegen.ImageInput{}, errors.New("image URL is missing a host")
		}
		if parsed.User != nil {
			return imagegen.ImageInput{}, errors.New("image URL must not contain credentials")
		}
		body, err := t.fetchReferenceImage(ctx, raw, limit)
		if err != nil {
			return imagegen.ImageInput{}, err
		}
		data = body
		filename = filepath.Base(parsed.Path)
	case strings.Contains(raw, "://"):
		return imagegen.ImageInput{}, fmt.Errorf("unsupported image URL scheme in %q", raw)
	default:
		resolved, err := fstools.ValidatePathWithAllowPaths(
			raw,
			t.workspace,
			t.restrictToWorkspace,
			t.allowReadPaths,
		)
		if err != nil {
			return imagegen.ImageInput{}, fmt.Errorf("invalid image path: %w", err)
		}
		body, err := readReferenceFile(resolved, limit)
		if err != nil {
			return imagegen.ImageInput{}, err
		}
		data = body
		filename = filepath.Base(resolved)
	}

	contentType := detectImageMIME(data)
	if contentType == "" {
		return imagegen.ImageInput{}, errors.New("reference content is not a supported image")
	}
	dims, err := media.InspectImageBytes(data)
	if err != nil {
		return imagegen.ImageInput{}, fmt.Errorf("invalid reference image: %w", err)
	}
	if err := media.ValidateImageDimensions(dims, media.MaxImagePixels); err != nil {
		return imagegen.ImageInput{}, fmt.Errorf("rejected reference image: %w", err)
	}
	if strings.TrimSpace(filename) == "" || filename == "." {
		filename = "reference" + imageExtension(contentType)
	} else {
		filename = imageDisplayName(filename, contentType)
	}
	return imagegen.ImageInput{
		Data:     data,
		MIMEType: contentType,
		Filename: filename,
	}, nil
}

func readReferenceFile(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("image file not found: %w", err)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return nil, errors.New("image path is not a regular file")
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("reference image exceeds %d bytes", limit)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open reference image: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read reference image: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("reference image exceeds %d bytes", limit)
	}
	return data, nil
}

func (t *GenerateImageTool) fetchReferenceImage(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	if err := utils.ValidateSafeHTTPURL(rawURL, nil, nil); err != nil {
		return nil, fmt.Errorf("rejected image URL: %w", err)
	}
	fetchCtx, cancel := context.WithTimeout(ctx, generateImageReferenceTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create reference image request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "image/*,*/*;q=0.8")
	utils.AllowConfiguredProxyFirstHop(req, t.client.Transport)
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download reference image: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("reference image download returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read reference image: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("reference image exceeds %d bytes", limit)
	}
	return data, nil
}
