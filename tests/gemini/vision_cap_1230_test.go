package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dirstral/dir2mcp/internal/model"
)

// SPEC §8.1.10 (spec 0.114.0, #1230), kind gemini: the per-call cap is
// generationConfig.maxOutputTokens. A request with no cap of its own carries
// none, as in earlier versions. An answer with finishReason MAX_TOKENS is a cut
// answer, not a valid answer.
func TestVisionCap1230_MaxOutputTokensAndCutAnswer(t *testing.T) {
	var configs []map[string]any
	finish := "STOP"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gc, _ := body["generationConfig"].(map[string]any)
		configs = append(configs, gc)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"caption\":\"a red ca"}]},"finishReason":"` + finish + `"}]}`))
	}))
	defer srv.Close()
	c := newClient(srv.URL)
	c.DefaultVisionModel = "gemini-vl"
	img := []model.Image{{MIME: "image/png", Data: []byte{1}}}
	if _, err := c.GenerateWithImagesMaxTokens(context.Background(), "describe", img, 512); err != nil {
		t.Fatalf("GenerateWithImagesMaxTokens: %v", err)
	}
	if _, err := c.GenerateWithImages(context.Background(), "describe", img); err != nil {
		t.Fatalf("GenerateWithImages: %v", err)
	}
	if len(configs) != 2 {
		t.Fatalf("requests = %d, want 2", len(configs))
	}
	if configs[0]["maxOutputTokens"] != float64(512) || configs[0]["temperature"] != float64(0) {
		t.Fatalf("generationConfig = %v, want maxOutputTokens 512 and temperature 0", configs[0])
	}
	if _, ok := configs[1]["maxOutputTokens"]; ok || configs[1]["temperature"] != float64(0) {
		t.Fatalf("generationConfig = %v, want no cap and temperature 0, as before", configs[1])
	}

	finish = "MAX_TOKENS"
	out, err := c.GenerateWithImagesMaxTokens(context.Background(), "describe", img, 512)
	if !errors.Is(err, model.ErrVisionAnswerCut) || out != "" {
		t.Fatalf("out = %q, err = %v; want a cut answer error", out, err)
	}
	if !strings.Contains(err.Error(), "512 tokens") || strings.Contains(err.Error(), "red ca") {
		t.Fatalf("message = %q, want the cap and never the answer text", err.Error())
	}
	if len(configs) != 3 {
		t.Fatalf("requests = %d, want 3: a cut answer is not retried", len(configs))
	}
}

// A MAX_TOKENS candidate can carry no content object or an empty one: it is
// still a cut answer, not a malformed response, so the stop rule counts it.
func TestVisionCap1230_CutAnswerWithoutContent(t *testing.T) {
	for name, candidate := range map[string]string{
		"absent content": `{"finishReason":"MAX_TOKENS"}`,
		"empty content":  `{"content":{},"finishReason":"MAX_TOKENS"}`,
		"no parts":       `{"content":{"parts":[]},"finishReason":"MAX_TOKENS"}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"candidates":[` + candidate + `]}`))
			}))
			defer srv.Close()
			c := newClient(srv.URL)
			c.DefaultVisionModel = "gemini-vl"
			img := []model.Image{{MIME: "image/png", Data: []byte{1}}}
			out, err := c.GenerateWithImagesMaxTokens(context.Background(), "describe", img, 512)
			if !errors.Is(err, model.ErrVisionAnswerCut) || out != "" {
				t.Fatalf("out = %q, err = %v; want a cut answer error", out, err)
			}
		})
	}
}
