package tests

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dirstral/dir2mcp/internal/captions"
	"github.com/dirstral/dir2mcp/internal/model"
	"github.com/dirstral/dir2mcp/internal/provider"
)

// SPEC §8.11.5 (spec 0.114.0, #1230): media.captions.max_output_tokens joins
// the caption identity only when it is set, so the identity of a corpus that
// never set the key does not change on upgrade.

var capProfile = provider.Profile{Name: "local-vl", Kind: provider.KindOpenAI, BaseURL: "http://127.0.0.1:8000/v1", VisionModel: "qwen-vl"}

// legacyIdentityJSON is the canonical identity JSON of the code before the
// key existed: five fields in this order.
func legacyIdentityJSON(p provider.Profile, prompt string, height, maxImages int, gapS string) string {
	return fmt.Sprintf(`{"vision":%q,"prompt_sha256":%q,"image_height":%d,"max_images":%d,"max_keyframe_gap_s":%s}`,
		provider.VisionIdentity(p), captions.PromptSHA256(prompt), height, maxImages, gapS)
}

func TestCaptionCap1230_IdentityUnchangedWhenUnset(t *testing.T) {
	want := legacyIdentityJSON(capProfile, captions.DefaultPrompt, 720, 1, "60")
	sum := sha256.Sum256([]byte(want))
	wantHash := hex.EncodeToString(sum[:])
	id := captions.NewIdentity(capProfile, captions.DefaultPrompt, 720, 1, 60, 0)
	if id.JSON() != want {
		t.Fatalf("identity JSON = %s, want the earlier identity %s", id.JSON(), want)
	}
	if id.Hash() != wantHash {
		t.Fatalf("identity hash = %s, want the earlier hash %s", id.Hash(), wantHash)
	}
}

func TestCaptionCap1230_OtherValueChangesIdentity(t *testing.T) {
	base := captions.NewIdentity(capProfile, captions.DefaultPrompt, 720, 1, 60, 0)
	small := captions.NewIdentity(capProfile, captions.DefaultPrompt, 720, 1, 60, 512)
	if small.Hash() == base.Hash() {
		t.Fatal("a cap of 512 must change the caption identity hash")
	}
	if !strings.HasSuffix(small.JSON(), `,"max_output_tokens":512}`) {
		t.Fatalf("identity JSON = %s, want max_output_tokens last", small.JSON())
	}
	other := captions.NewIdentity(capProfile, captions.DefaultPrompt, 720, 1, 60, 1024)
	if other.Hash() == small.Hash() || other.Hash() == base.Hash() {
		t.Fatal("each set cap must give its own identity")
	}
	// A set 4096 is not the unset key: on gemini it sends a cap where the
	// unset key sends none, and answers stored before the key existed may be
	// cut answers. It is its own identity.
	legacy := captions.NewIdentity(capProfile, captions.DefaultPrompt, 720, 1, 60, 4096)
	if legacy.Hash() == base.Hash() || !strings.HasSuffix(legacy.JSON(), `,"max_output_tokens":4096}`) {
		t.Fatalf("a set 4096 must join the identity: %s", legacy.JSON())
	}
	if again := captions.NewIdentity(capProfile, captions.DefaultPrompt, 720, 1, 60, 512); again.Hash() != small.Hash() {
		t.Fatal("equal caps must give equal identities")
	}
}

// SPEC §8.11.6: a cut answer counts with the 400 failures toward the stop
// after ten in a row, and a success breaks the row.
func TestCaptionCap1230_CutAnswersStopAfterTen(t *testing.T) {
	cut := model.VisionAnswerCutError("OPENAI_FAILED", 512, "finish_reason=length")
	if !errors.Is(cut, model.ErrVisionAnswerCut) {
		t.Fatal("a cut answer error must wrap ErrVisionAnswerCut")
	}
	bad := &model.ProviderError{Code: "OPENAI_FAILED", Message: "context length", StatusCode: 400}

	var rule captions.StopRule
	for i := 1; i < captions.BadRequestStopAfter; i++ {
		err := cut
		if i%2 == 0 {
			err = bad
		}
		if rule.Observe(err) != nil {
			t.Fatalf("failure %d stopped the step before %d", i, captions.BadRequestStopAfter)
		}
	}
	cause := rule.Observe(cut)
	if cause == nil || !rule.Stopped() {
		t.Fatalf("the %dth failure in a row must stop the step", captions.BadRequestStopAfter)
	}
	if !strings.Contains(cause.Error(), "cut answer") {
		t.Fatalf("stop cause = %v, want it to name the cut answers", cause)
	}

	var broken captions.StopRule
	for i := 1; i < captions.BadRequestStopAfter; i++ {
		_ = broken.Observe(cut)
	}
	_ = broken.Observe(nil)
	if broken.Observe(cut) != nil || broken.Stopped() {
		t.Fatal("a success must break the row of cut answers")
	}
}

func TestCaptionCap1230_CutErrorMessage(t *testing.T) {
	err := model.VisionAnswerCutError("GEMINI_FAILED", 0, "finishReason=MAX_TOKENS")
	var pe *model.ProviderError
	if !errors.As(err, &pe) || pe.Retryable || pe.Code != "GEMINI_FAILED" {
		t.Fatalf("err = %#v, want a non-retryable GEMINI_FAILED provider error", err)
	}
	if !strings.Contains(err.Error(), "carried no cap") {
		t.Fatalf("message = %q, want it to say that the request carried no cap", err.Error())
	}
	if msg := model.VisionAnswerCutError("OPENAI_FAILED", 512, "finish_reason=length").Error(); !strings.Contains(msg, "512 tokens") {
		t.Fatalf("message = %q, want it to name the cap that was sent", msg)
	}
}
