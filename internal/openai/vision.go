package openai

import (
	"context"
	"encoding/base64"
	"strings"

	"github.com/elsefind/dir2mcp/internal/model"
)

var _ model.VisionGenerator = (*Client)(nil)

// visionPart is one OpenAI chat content part of a vision request (SPEC
// §8.1.10): the prompt as a text part, then one image_url part for each image
// with a data: URL. An image is never sent by a remote URL.
type visionPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *visionImageURL `json:"image_url,omitempty"`
}

type visionImageURL struct {
	URL string `json:"url"`
}

// GenerateWithImages implements model.VisionGenerator via
// {base}/chat/completions with content parts. Vision under kind openai is
// endpoint- and model-dependent (SPEC 8.1.2 footnote 4): a server or model that
// does not read images answers with an error, which is returned as a provider
// error at first use. An empty answer is a valid answer. The request carries
// the client's default cap (GenerationMaxTokens, else 4096).
func (c *Client) GenerateWithImages(ctx context.Context, prompt string, images []model.Image) (string, error) {
	return c.GenerateWithImagesMaxTokens(ctx, prompt, images, 0)
}

// GenerateWithImagesMaxTokens is GenerateWithImages with a per-call cap on the
// answer (SPEC §8.1.10), sent in the cap field of the chat path. A maxTokens
// <= 0 falls back to the client's default cap.
func (c *Client) GenerateWithImagesMaxTokens(ctx context.Context, prompt string, images []model.Image, maxTokens int) (string, error) {
	if c.missingRequiredKey() {
		return "", &model.ProviderError{Code: "OPENAI_AUTH", Message: "missing OpenAI API key", Retryable: false}
	}
	visionModel := strings.TrimSpace(c.DefaultVisionModel)
	if visionModel == "" {
		return "", &model.ProviderError{Code: "OPENAI_FAILED", Message: "no vision model is set", Retryable: false}
	}
	if err := model.ValidateVisionRequest(prompt, images); err != nil {
		return "", &model.ProviderError{Code: "OPENAI_FAILED", Message: err.Error(), Retryable: false}
	}
	parts := make([]visionPart, 0, len(images)+1)
	parts = append(parts, visionPart{Type: "text", Text: prompt})
	for _, img := range images {
		url := "data:" + model.VisionMIME(img.MIME) + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
		parts = append(parts, visionPart{Type: "image_url", ImageURL: &visionImageURL{URL: url}})
	}
	out, err := c.complete(ctx, visionModel, parts, maxTokens)
	if err != nil {
		return "", err
	}
	// An answer that stopped at the cap is cut, with text or without: it is
	// not a valid answer (SPEC §8.1.10). The vision client carries no
	// reasoning allowance, so capSent is the cap of the step.
	if out.finishReason == "length" {
		return "", model.VisionAnswerCutError("OPENAI_FAILED", out.capSent, "finish_reason=length")
	}
	if out.noContent {
		return "", errNoContent()
	}
	return out.text, nil
}
