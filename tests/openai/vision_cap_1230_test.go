package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dirstral/dir2mcp/internal/model"
	"github.com/dirstral/dir2mcp/internal/provider"
	"github.com/dirstral/dir2mcp/internal/providerfactory"
)

// SPEC §8.1.10 (spec 0.114.0, #1230): a vision request carries a per-call cap.
// A request with no cap of its own carries 4096, the cap of earlier versions.
// An answer that stopped at the cap is a provider error, not a valid answer.

type visionCapServer struct {
	mu     sync.Mutex
	bodies []map[string]any
	finish string
	text   string
}

func (s *visionCapServer) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		finish, text := s.finish, s.text
		s.mu.Unlock()
		if finish == "" {
			finish = "stop"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{
			"message": map[string]any{"content": text}, "finish_reason": finish,
		}}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// capOf returns the cap field of a request body and checks that it carries
// exactly one of the two spellings.
func capOf(t *testing.T, body map[string]any) float64 {
	t.Helper()
	modern, hasModern := body["max_completion_tokens"]
	legacy, hasLegacy := body["max_tokens"]
	if hasModern == hasLegacy {
		t.Fatalf("body = %v, want exactly one cap field", body)
	}
	if hasModern {
		return modern.(float64)
	}
	return legacy.(float64)
}

var capImage = []model.Image{{MIME: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}}

func TestVisionCap1230_PerCallCapReachesTheRequest(t *testing.T) {
	s := &visionCapServer{text: `{"caption":"a red car"}`}
	c := newClient(s.start(t))
	c.DefaultVisionModel = "qwen-vl"
	if _, err := c.GenerateWithImagesMaxTokens(context.Background(), "describe", capImage, 512); err != nil {
		t.Fatalf("GenerateWithImagesMaxTokens: %v", err)
	}
	if _, err := c.GenerateWithImagesMaxTokens(context.Background(), "describe", capImage, 0); err != nil {
		t.Fatalf("GenerateWithImagesMaxTokens(0): %v", err)
	}
	if _, err := c.GenerateWithImages(context.Background(), "describe", capImage); err != nil {
		t.Fatalf("GenerateWithImages: %v", err)
	}
	want := []float64{512, 4096, 4096}
	for i, w := range want {
		if got := capOf(t, s.bodies[i]); got != w {
			t.Fatalf("request %d cap = %v, want %v", i, got, w)
		}
	}
}

// The factory's vision client gets none of the chat request keys (SPEC
// §8.1.11): a reasoning allowance on the profile never grows a vision cap.
func TestVisionCap1230_ChatKeysDoNotChangeTheVisionCap(t *testing.T) {
	s := &visionCapServer{text: "a red car"}
	gen, err := providerfactory.Vision(provider.Profile{
		Name: "local-vl", Kind: provider.KindOpenAI, BaseURL: s.start(t), APIKey: "k",
		VisionModel: "qwen-vl", ChatMaxTokens: 100, ChatReasoningTokens: 4096,
	})
	if err != nil {
		t.Fatalf("Vision: %v", err)
	}
	if _, err := gen.GenerateWithImagesMaxTokens(context.Background(), "describe", capImage, 512); err != nil {
		t.Fatalf("GenerateWithImagesMaxTokens: %v", err)
	}
	if _, err := gen.GenerateWithImages(context.Background(), "describe", capImage); err != nil {
		t.Fatalf("GenerateWithImages: %v", err)
	}
	if got := capOf(t, s.bodies[0]); got != 512 {
		t.Fatalf("cap = %v, want 512 with no allowance", got)
	}
	if got := capOf(t, s.bodies[1]); got != 4096 {
		t.Fatalf("default cap = %v, want 4096, not chat_max_tokens", got)
	}
	if _, ok := s.bodies[0]["reasoning_effort"]; ok {
		t.Fatal("a vision request must not carry reasoning_effort")
	}
}

func TestVisionCap1230_CutAnswerIsAnError(t *testing.T) {
	for _, text := range []string{`{"caption":"a red ca`, ""} {
		s := &visionCapServer{text: text, finish: "length"}
		c := newClient(s.start(t))
		c.DefaultVisionModel = "qwen-vl"
		out, err := c.GenerateWithImagesMaxTokens(context.Background(), "describe", capImage, 512)
		if !errors.Is(err, model.ErrVisionAnswerCut) || out != "" {
			t.Fatalf("text %q: out = %q, err = %v; want a cut answer error", text, out, err)
		}
		var pe *model.ProviderError
		if !errors.As(err, &pe) || pe.Retryable || pe.Code != "OPENAI_FAILED" {
			t.Fatalf("err = %#v, want a non-retryable OPENAI_FAILED", err)
		}
		if !strings.Contains(err.Error(), "512 tokens") || strings.Contains(err.Error(), "red ca") {
			t.Fatalf("message = %q, want the cap and never the answer text", err.Error())
		}
		if len(s.bodies) != 1 {
			t.Fatalf("requests = %d, want 1: a cut answer is not retried", len(s.bodies))
		}
	}
}
