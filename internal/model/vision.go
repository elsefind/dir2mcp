package model

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Image is one image of a vision request (SPEC §8.1.10). Data holds the raw
// image bytes; an adapter encodes them as base64 inline data. An image is never
// sent by URL, so a provider never reads a location that the corpus did not
// give it.
type Image struct {
	MIME string
	Data []byte
}

// VisionGenerator is the image input capability (SPEC §8.1.10): one user turn
// with the prompt text and the images, in that order, and no conversation
// history. The answer is the text of the first answer. An empty answer is a
// valid answer, not an error. An answer that stopped at its output cap is an
// error that wraps ErrVisionAnswerCut. A model that rejects images, an HTTP error and a
// body that does not decode are provider errors with the codes of the chat
// path.
type VisionGenerator interface {
	// GenerateWithImages sends the request with the adapter's default cap:
	// the cap of earlier versions (4096 tokens for kinds openai and
	// anthropic, no cap for kind gemini).
	GenerateWithImages(ctx context.Context, prompt string, images []Image) (string, error)
	// GenerateWithImagesMaxTokens is GenerateWithImages with a per-call cap on
	// the answer (SPEC §8.1.10): max_completion_tokens or max_tokens for kind
	// openai, max_tokens for kind anthropic, generationConfig.maxOutputTokens
	// for kind gemini. A maxTokens <= 0 uses the adapter's default cap, so the
	// request is that of GenerateWithImages. The chat request keys of SPEC
	// §8.1.11 never change a vision cap.
	GenerateWithImagesMaxTokens(ctx context.Context, prompt string, images []Image, maxTokens int) (string, error)
}

// ErrVisionAnswerCut marks a vision answer that stopped at its output cap
// (SPEC §8.1.10): finish_reason "length" (kind openai), stop_reason
// "max_tokens" (kind anthropic) or finishReason "MAX_TOKENS" (kind gemini).
// The answer is cut, so it is not a valid answer. Adapters return it as the
// Cause of a non-retryable ProviderError, so errors.Is finds it.
var ErrVisionAnswerCut = errors.New("the vision answer stopped at its output cap")

// VisionAnswerCutError is the provider error of a cut vision answer (SPEC
// §8.1.10). code is the adapter's failure code (the codes of the chat path).
// capSent is the cap that the request carried; zero means that it carried
// none, so the model's own limit cut the answer. It is not retryable: the same
// request stops again. The message never carries the answer text.
func VisionAnswerCutError(code string, capSent int, reason string) error {
	limit := "the model's own output limit (the request carried no cap)"
	if capSent > 0 {
		limit = fmt.Sprintf("the output cap of %d tokens", capSent)
	}
	return &ProviderError{
		Code:       code,
		Message:    fmt.Sprintf("the vision answer stopped at %s (%s); a cut answer is not a valid answer", limit, reason),
		Retryable:  false,
		StatusCode: http.StatusOK,
		Cause:      ErrVisionAnswerCut,
	}
}

// The bounds of one vision request (SPEC §8.1.10). The daemon rejects a larger
// request before it sends it.
const (
	// MaxVisionImages is the largest number of images in one request.
	MaxVisionImages = 8
	// MaxVisionImageEncodedBytes is the largest size of one image after base64
	// encoding.
	MaxVisionImageEncodedBytes = 4 << 20
)

// ValidateVisionRequest checks a vision request against SPEC §8.1.10 before an
// adapter sends it: a prompt, one to MaxVisionImages images, each image
// image/jpeg or image/png with data, and each image at most
// MaxVisionImageEncodedBytes after base64 encoding. The error names the first
// problem. It never holds image bytes.
func ValidateVisionRequest(prompt string, images []Image) error {
	if strings.TrimSpace(prompt) == "" {
		return fmt.Errorf("vision request has no prompt")
	}
	if len(images) == 0 {
		return fmt.Errorf("vision request has no image")
	}
	if len(images) > MaxVisionImages {
		return fmt.Errorf("vision request has %d images; the limit is %d", len(images), MaxVisionImages)
	}
	for i, img := range images {
		if !VisionMIMEAllowed(img.MIME) {
			return fmt.Errorf("vision image %d has type %q; only image/jpeg and image/png are sent", i, img.MIME)
		}
		if len(img.Data) == 0 {
			return fmt.Errorf("vision image %d is empty", i)
		}
		if n := base64.StdEncoding.EncodedLen(len(img.Data)); n > MaxVisionImageEncodedBytes {
			return fmt.Errorf("vision image %d is %d bytes after encoding; the limit is %d", i, n, MaxVisionImageEncodedBytes)
		}
	}
	return nil
}

// VisionMIMEAllowed reports whether mime is a type that the daemon sends in a
// vision request (SPEC §8.1.10): image/jpeg or image/png. The comparison
// ignores case and surrounding space but not parameters.
func VisionMIMEAllowed(mime string) bool {
	switch VisionMIME(mime) {
	case "image/jpeg", "image/png":
		return true
	default:
		return false
	}
}

// VisionMIME returns the canonical form of a MIME type: lowercase, with no
// surrounding space. Adapters put this form on the wire.
func VisionMIME(mime string) string {
	return strings.ToLower(strings.TrimSpace(mime))
}
