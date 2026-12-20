package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/elsefind/dir2mcp/internal/model"
)

// SPEC §8.1.10 (spec 0.114.0, #1230), kind anthropic: the per-call cap is
// max_tokens; a request with no cap of its own carries 4096; an answer with
// stop_reason max_tokens is a cut answer, not a valid answer.
func TestVisionCap1230_MaxTokensAndCutAnswer(t *testing.T) {
	var caps []float64
	stop := "end_turn"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		caps = append(caps, body["max_tokens"].(float64))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []map[string]any{{"type": "text", "text": `{"caption":"a red ca`}},
			"stop_reason": stop,
		})
	}))
	defer srv.Close()
	c := newClient(srv.URL)
	c.DefaultVisionModel = "claude-vision"
	img := []model.Image{{MIME: "image/png", Data: []byte{1}}}
	if _, err := c.GenerateWithImagesMaxTokens(context.Background(), "describe", img, 512); err != nil {
		t.Fatalf("GenerateWithImagesMaxTokens: %v", err)
	}
	if _, err := c.GenerateWithImages(context.Background(), "describe", img); err != nil {
		t.Fatalf("GenerateWithImages: %v", err)
	}
	if len(caps) != 2 || caps[0] != 512 || caps[1] != 4096 {
		t.Fatalf("caps = %v, want [512 4096]", caps)
	}

	stop = "max_tokens"
	out, err := c.GenerateWithImagesMaxTokens(context.Background(), "describe", img, 512)
	if !errors.Is(err, model.ErrVisionAnswerCut) || out != "" {
		t.Fatalf("out = %q, err = %v; want a cut answer error", out, err)
	}
	var pe *model.ProviderError
	if !errors.As(err, &pe) || pe.Retryable || pe.Code != "ANTHROPIC_FAILED" || !strings.Contains(err.Error(), "512 tokens") {
		t.Fatalf("err = %v, want a non-retryable ANTHROPIC_FAILED that names the cap", err)
	}
	if len(caps) != 3 {
		t.Fatalf("requests = %d, want 3: a cut answer is not retried", len(caps))
	}
}
