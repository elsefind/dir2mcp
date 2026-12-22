package anthropic

import (
	"context"
	"encoding/base64"
	"strings"

	"github.com/elsefind/dir2mcp/internal/model"
)

var _ model.VisionGenerator = (*Client)(nil)

// visionBlock is one Messages API content block of a vision request (SPEC
// §8.1.10): the prompt as a text block, then one base64 image block for each
// image. An image is never sent by URL.
type visionBlock struct {
	Type   string             `json:"type"`
	Text   string             `json:"text,omitempty"`
	Source *visionImageSource `json:"source,omitempty"`
}

type visionImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// GenerateWithImages implements model.VisionGenerator via {base}/v1/messages
// with image content blocks after the text block. An empty answer is a valid
// answer. The request carries the default max_tokens (4096).
func (c *Client) GenerateWithImages(ctx context.Context, prompt string, images []model.Image) (string, error) {
	return c.GenerateWithImagesMaxTokens(ctx, prompt, images, 0)
}

// GenerateWithImagesMaxTokens is GenerateWithImages with max_tokens set to
// maxTokens for this call (SPEC §8.1.10). A maxTokens <= 0 uses the default
// max_tokens (4096), which the Messages API requires on every request.
func (c *Client) GenerateWithImagesMaxTokens(ctx context.Context, prompt string, images []model.Image, maxTokens int) (string, error) {
	if strings.TrimSpace(c.APIKey) == "" {
		return "", &model.ProviderError{Code: "ANTHROPIC_AUTH", Message: "missing Anthropic API key", Retryable: false}
	}
	visionModel := strings.TrimSpace(c.DefaultVisionModel)
	if visionModel == "" {
		return "", &model.ProviderError{Code: "ANTHROPIC_FAILED", Message: "no vision model is set", Retryable: false}
	}
	if err := model.ValidateVisionRequest(prompt, images); err != nil {
		return "", &model.ProviderError{Code: "ANTHROPIC_FAILED", Message: err.Error(), Retryable: false}
	}
	blocks := make([]visionBlock, 0, len(images)+1)
	blocks = append(blocks, visionBlock{Type: "text", Text: prompt})
	for _, img := range images {
		blocks = append(blocks, visionBlock{Type: "image", Source: &visionImageSource{
			Type:      "base64",
			MediaType: model.VisionMIME(img.MIME),
			Data:      base64.StdEncoding.EncodeToString(img.Data),
		}})
	}
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	out, err := c.complete(ctx, visionModel, blocks, maxTokens)
	if err != nil {
		return "", err
	}
	// An answer that stopped at max_tokens is cut, with text or without: it
	// is not a valid answer (SPEC §8.1.10).
	if out.stopReason == "max_tokens" {
		return "", model.VisionAnswerCutError("ANTHROPIC_FAILED", maxTokens, "stop_reason=max_tokens")
	}
	return out.text, nil
}
