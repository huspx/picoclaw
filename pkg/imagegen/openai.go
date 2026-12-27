package imagegen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
)

const (
	openaiDefaultBaseURL   = "https://api.openai.com/v1"
	openaiDefaultSubmitURL = "/images/generations"
	openaiDefaultEditURL   = "/images/edits"
	openaiDefaultTimeout   = 600
	openaiMaxResponse      = 16 << 20
	openaiMaxReferenceSize = 50 << 20
)

// OpenAIProvider calls an OpenAI-compatible Images API. It supports text to
// image generation (POST /images/generations) and single-reference image
// editing (POST /images/edits, multipart).
type OpenAIProvider struct {
	baseURL    string
	submitPath string
	editPath   string
	model      string
	size       string
	timeout    time.Duration
	apiKey     string
	client     *http.Client
}

// NewOpenAIProvider builds an OpenAI-compatible provider from the dashboard
// profile. The model is required because third-party compatible gateways use
// different model identifiers; a default is intentionally not guessed.
func NewOpenAIProvider(profile config.GenerateImageProviderConfig) (*OpenAIProvider, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/")
	if baseURL == "" {
		baseURL = openaiDefaultBaseURL
	}
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		return nil, fmt.Errorf("image generation base_url must be http(s)")
	}
	apiKey := strings.TrimSpace(profile.APIKey.String())
	if apiKey == "" {
		return nil, fmt.Errorf("image generation api_key is not configured")
	}
	model := strings.TrimSpace(profile.Model)
	if model == "" {
		return nil, fmt.Errorf("image generation model is not configured")
	}
	timeout := profile.TimeoutSeconds
	if timeout <= 0 {
		timeout = openaiDefaultTimeout
	}
	if timeout < 60 {
		timeout = 60
	}
	if timeout > 1800 {
		timeout = 1800
	}
	return &OpenAIProvider{
		baseURL:    baseURL,
		submitPath: normalizePath(profile.SubmitPath, openaiDefaultSubmitURL),
		editPath:   normalizePath(profile.EditPath, openaiDefaultEditURL),
		model:      model,
		size:       strings.TrimSpace(profile.Size),
		timeout:    time.Duration(timeout) * time.Second,
		apiKey:     apiKey,
		client:     &http.Client{Timeout: time.Duration(timeout) * time.Second},
	}, nil
}

func (p *OpenAIProvider) Name() string { return "openai-image" }

func (p *OpenAIProvider) Generate(ctx context.Context, req Request) ([]string, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return nil, fmt.Errorf("image prompt is required")
	}
	count := normalizeImageCount(req.Count)

	size := p.size
	if size == "" {
		size = openaiSizeForAspectRatio(req.AspectRatio)
	}
	body := map[string]any{
		"model":  p.model,
		"prompt": prompt,
		"n":      count,
	}
	if size != "" {
		body["size"] = size
	}
	if quality := openAIQuality(req.Quality); quality != "" {
		body["quality"] = quality
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode image request: %w", err)
	}
	genCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	reqHTTP, err := http.NewRequestWithContext(
		genCtx,
		http.MethodPost,
		p.baseURL+p.submitPath,
		bytes.NewReader(payload),
	)
	if err != nil {
		return nil, fmt.Errorf("create image request: %w", err)
	}
	reqHTTP.Header.Set("Content-Type", "application/json")
	reqHTTP.Header.Set("Authorization", "Bearer "+p.apiKey)
	return p.doImageRequest(reqHTTP)
}

func (p *OpenAIProvider) Edit(ctx context.Context, req EditRequest) ([]string, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return nil, fmt.Errorf("image edit prompt is required")
	}
	if len(req.Images) != 1 {
		return nil, fmt.Errorf("image editing requires exactly one reference image")
	}
	image := req.Images[0]
	if len(image.Data) == 0 {
		return nil, fmt.Errorf("reference image is empty")
	}
	if len(image.Data) > openaiMaxReferenceSize {
		return nil, fmt.Errorf("reference image exceeds %d bytes", openaiMaxReferenceSize)
	}
	count := normalizeImageCount(req.Count)

	size := p.size
	if size == "" {
		size = openaiSizeForAspectRatio(req.AspectRatio)
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	filename := strings.TrimSpace(image.Filename)
	if filename == "" {
		filename = "reference.png"
	}
	part, err := writer.CreateFormFile("image", filename)
	if err != nil {
		return nil, fmt.Errorf("encode image edit request: %w", err)
	}
	if _, err := part.Write(image.Data); err != nil {
		return nil, fmt.Errorf("encode image edit request: %w", err)
	}
	for _, field := range [][2]string{
		{"model", p.model},
		{"prompt", prompt},
	} {
		if err := writer.WriteField(field[0], field[1]); err != nil {
			return nil, fmt.Errorf("encode image edit request: %w", err)
		}
	}
	if err := writer.WriteField("n", fmt.Sprintf("%d", count)); err != nil {
		return nil, fmt.Errorf("encode image edit request: %w", err)
	}
	if size != "" {
		if err := writer.WriteField("size", size); err != nil {
			return nil, fmt.Errorf("encode image edit request: %w", err)
		}
	}
	if quality := openAIQuality(req.Quality); quality != "" {
		if err := writer.WriteField("quality", quality); err != nil {
			return nil, fmt.Errorf("encode image edit request: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("encode image edit request: %w", err)
	}

	editCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	reqHTTP, err := http.NewRequestWithContext(
		editCtx,
		http.MethodPost,
		p.baseURL+p.editPath,
		&body,
	)
	if err != nil {
		return nil, fmt.Errorf("create image edit request: %w", err)
	}
	reqHTTP.Header.Set("Content-Type", writer.FormDataContentType())
	reqHTTP.Header.Set("Authorization", "Bearer "+p.apiKey)
	return p.doImageRequest(reqHTTP)
}

func (p *OpenAIProvider) doImageRequest(reqHTTP *http.Request) ([]string, error) {
	resp, err := p.client.Do(reqHTTP)
	if err != nil {
		return nil, fmt.Errorf("image provider request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, openaiMaxResponse))
	if err != nil {
		return nil, fmt.Errorf("read image provider response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("image provider returned HTTP %d: %s", resp.StatusCode, imageProviderErrorMessage(raw))
	}
	var parsed struct {
		Data []struct {
			URL     string `json:"url"`
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode image provider response: %w", err)
	}
	out := make([]string, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		if u := strings.TrimSpace(item.URL); u != "" {
			out = append(out, u)
			continue
		}
		if b64 := strings.TrimSpace(item.B64JSON); b64 != "" {
			out = append(out, imageDataURIFromBase64(b64))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("image generation returned no images")
	}
	return out, nil
}

func normalizeImageCount(count int) int {
	if count <= 0 {
		return 1
	}
	if count > 4 {
		return 4
	}
	return count
}

func openaiSizeForAspectRatio(ratio string) string {
	switch strings.TrimSpace(ratio) {
	case "16:9", "4:3", "3:2":
		return "1536x1024"
	case "9:16", "3:4", "2:3":
		return "1024x1536"
	default:
		return "1024x1024"
	}
}

func openAIQuality(quality string) string {
	switch strings.TrimSpace(quality) {
	case "lowres":
		return "low"
	case "midres":
		return "medium"
	case "highres":
		return "high"
	default:
		return ""
	}
}
