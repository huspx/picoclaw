package imagegen

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func testOpenAIProfile(baseURL string) config.GenerateImageProviderConfig {
	return config.GenerateImageProviderConfig{
		BaseURL:        baseURL,
		SubmitPath:     "/images/generations",
		EditPath:       "/images/edits",
		Model:          "gpt-image-test",
		TimeoutSeconds: 60,
		APIKey:         *config.NewSecureString("openai-image-key"),
	}
}

func TestOpenAIProviderGenerateRequestAndResponses(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/generations" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer openai-image-key" {
			t.Errorf("Authorization = %q", got)
		}
		requests++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body["model"] != "gpt-image-test" || body["prompt"] != "一只橘猫" {
			t.Errorf("request body = %#v", body)
		}
		if _, exists := body["response_format"]; exists {
			t.Errorf("response_format must not be sent by default: %#v", body)
		}
		if requests == 1 {
			if body["size"] != "1536x1024" {
				t.Errorf("size = %#v, want 1536x1024", body["size"])
			}
			if body["n"] != float64(2) {
				t.Errorf("n = %#v, want 2", body["n"])
			}
			if body["quality"] != "high" {
				t.Errorf("quality = %#v, want high", body["quality"])
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []any{map[string]any{"url": "https://cdn.example.test/out.png"}},
			})
			return
		}
		if body["size"] != "1024x1024" {
			t.Errorf("default size = %#v, want 1024x1024", body["size"])
		}
		if body["n"] != float64(1) {
			t.Errorf("default n = %#v, want 1", body["n"])
		}
		if _, exists := body["quality"]; exists {
			t.Errorf("default quality must be omitted: %#v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{
				map[string]any{
					"b64_json": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAFgwJ/lK3Q6wAAAABJRU5ErkJggg==",
				},
			},
		})
	}))
	defer server.Close()

	provider, err := NewOpenAIProvider(testOpenAIProfile(server.URL + "/v1"))
	if err != nil {
		t.Fatalf("NewOpenAIProvider: %v", err)
	}
	images, err := provider.Generate(context.Background(), Request{
		Prompt:      "一只橘猫",
		Count:       2,
		AspectRatio: "16:9",
		Quality:     "highres",
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if len(images) != 1 || images[0] != "https://cdn.example.test/out.png" {
		t.Fatalf("first images = %v", images)
	}
	images, err = provider.Generate(context.Background(), Request{Prompt: "一只橘猫"})
	if err != nil {
		t.Fatalf("Generate b64: %v", err)
	}
	if len(images) != 1 || !strings.HasPrefix(images[0], "data:image/png;base64,") {
		t.Fatalf("b64 images = %v", images)
	}
}

func TestOpenAIProviderGenerateSizeAndQualityMapping(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{map[string]any{"url": "https://cdn.example.test/out.png"}},
		})
	}))
	defer server.Close()

	profile := testOpenAIProfile(server.URL)
	provider, err := NewOpenAIProvider(profile)
	if err != nil {
		t.Fatalf("NewOpenAIProvider: %v", err)
	}
	if openaiSizeForAspectRatio("9:16") != "1024x1536" {
		t.Fatal("portrait aspect ratio must map to 1024x1536")
	}
	if openAIQuality("lowres") != "low" || openAIQuality("midres") != "medium" ||
		openAIQuality("highres") != "high" || openAIQuality("normal") != "" {
		t.Fatal("quality mapping mismatch")
	}
	images, err := provider.Generate(context.Background(), Request{Prompt: "cat"})
	if err != nil || len(images) != 1 {
		t.Fatalf("Generate = %v, %v", images, err)
	}
}

func TestOpenAIProviderEditMultipartSingleReference(t *testing.T) {
	pngData := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	}
	var sawRequest bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawRequest = true
		if r.URL.Path != "/images/edits" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer openai-image-key" {
			t.Errorf("Authorization = %q", got)
		}
		mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "multipart/form-data" {
			t.Fatalf("Content-Type = %q (%v)", r.Header.Get("Content-Type"), err)
		}
		reader := multipart.NewReader(r.Body, params["boundary"])
		fields := map[string]string{}
		var imageName string
		var imageBytes []byte
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("NextPart: %v", err)
			}
			data, err := io.ReadAll(part)
			if err != nil {
				t.Fatalf("ReadAll part: %v", err)
			}
			if part.FormName() == "image" {
				imageName = part.FileName()
				imageBytes = data
				continue
			}
			fields[part.FormName()] = string(data)
		}
		if imageName != "ref.png" || string(imageBytes) != string(pngData) {
			t.Errorf("image part = %q %v", imageName, imageBytes)
		}
		if fields["model"] != "gpt-image-test" || fields["prompt"] != "把背景换成海边" ||
			fields["n"] != "1" {
			t.Errorf("fields = %#v", fields)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{map[string]any{"url": "https://cdn.example.test/edited.png"}},
		})
	}))
	defer server.Close()

	provider, err := NewOpenAIProvider(testOpenAIProfile(server.URL))
	if err != nil {
		t.Fatalf("NewOpenAIProvider: %v", err)
	}
	images, err := provider.Edit(context.Background(), EditRequest{
		Prompt: "把背景换成海边",
		Images: []ImageInput{{Data: pngData, MIMEType: "image/png", Filename: "ref.png"}},
	})
	if err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if !sawRequest {
		t.Fatal("expected a request to the edit endpoint")
	}
	if len(images) != 1 || images[0] != "https://cdn.example.test/edited.png" {
		t.Fatalf("edited images = %v", images)
	}
}

func TestOpenAIProviderEditValidation(t *testing.T) {
	provider, err := NewOpenAIProvider(testOpenAIProfile("https://api.example.test"))
	if err != nil {
		t.Fatalf("NewOpenAIProvider: %v", err)
	}
	if _, err := provider.Edit(context.Background(), EditRequest{Prompt: "x"}); err == nil {
		t.Fatal("empty image list must fail")
	}
	if _, err := provider.Edit(context.Background(), EditRequest{
		Prompt: "x",
		Images: []ImageInput{{Data: []byte("a")}, {Data: []byte("b")}},
	}); err == nil {
		t.Fatal("multiple reference images must be rejected")
	}
	if _, err := provider.Edit(context.Background(), EditRequest{
		Images: []ImageInput{{Data: []byte("a")}},
	}); err == nil {
		t.Fatal("empty prompt must fail")
	}
}

func TestOpenAIProviderValidationAndHTTPError(t *testing.T) {
	profile := testOpenAIProfile("https://api.example.test")
	profile.APIKey = config.SecureString{}
	if _, err := NewOpenAIProvider(profile); err == nil {
		t.Fatal("missing api_key must fail")
	}
	profile = testOpenAIProfile("ftp://example.test")
	if _, err := NewOpenAIProvider(profile); err == nil {
		t.Fatal("non-http base_url must fail")
	}
	profile = testOpenAIProfile("https://api.example.test")
	profile.Model = ""
	if _, err := NewOpenAIProvider(profile); err == nil {
		t.Fatal("empty model must fail")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid token"}}`))
	}))
	defer server.Close()
	provider, err := NewOpenAIProvider(testOpenAIProfile(server.URL))
	if err != nil {
		t.Fatalf("NewOpenAIProvider: %v", err)
	}
	_, err = provider.Generate(context.Background(), Request{Prompt: "cat"})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "invalid token") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "openai-image-key") {
		t.Fatal("error must not leak API key")
	}
}

func TestResolveProviderSelectsOpenAI(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Tools.GenerateImage.ActiveProvider = config.ImageProviderOpenAI
	profile := cfg.Tools.GenerateImage.Providers[config.ImageProviderOpenAI]
	profile.APIKey = *config.NewSecureString("k")
	profile.Model = "gpt-image-test"
	cfg.Tools.GenerateImage.Providers[config.ImageProviderOpenAI] = profile
	provider, active, err := ResolveProvider(cfg)
	if err != nil {
		t.Fatalf("ResolveProvider: %v", err)
	}
	if active != config.ImageProviderOpenAI || provider.Name() != "openai-image" {
		t.Fatalf("active=%q provider=%q", active, provider.Name())
	}
	if _, ok := provider.(EditProvider); !ok {
		t.Fatal("OpenAI provider must implement EditProvider")
	}
}
