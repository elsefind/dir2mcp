package tests

import (
	"context"
	"strings"
	"testing"

	"github.com/elsefind/dir2mcp/internal/captions"
	"github.com/elsefind/dir2mcp/internal/config"
	"github.com/elsefind/dir2mcp/internal/model"
)

// SPEC §8.11.3, §8.11.5 (spec 0.114.0, #1230): each caption request carries
// media.captions.max_output_tokens as its cap when the key is set. Unset, the
// request is that of earlier versions. The cap joins the caption identity only
// when it is set, and a cut answer is a failure of the shot, never a caption.

func capOpts(maxTokens int) captionsOpts {
	return captionsOpts{mutate: func(c *config.Config) {
		v := maxTokens
		c.CaptionsMaxOutputTokens = &v
	}}
}

func (r *captionsRig) capsSent() []int {
	r.vis.mu.Lock()
	defer r.vis.mu.Unlock()
	return append([]int(nil), r.vis.caps...)
}

func (r *captionsRig) storedUnder(t *testing.T, contentHash string, maxTokens int) int {
	t.Helper()
	id := captions.NewIdentity(captionsProfile, captions.DefaultPrompt, config.DefaultCaptionsImageHeight, 1, config.DefaultShotsMaxKeyframeGapS, maxTokens)
	got, err := r.st.ShotCaptions(context.Background(), documentByPath(t, r.st, "news.mp4").DocID, contentHash, id.Hash())
	if err != nil {
		t.Fatalf("ShotCaptions: %v", err)
	}
	return len(got)
}

func TestCaptionCap1230_UnsetSendsNoCapOfItsOwn(t *testing.T) {
	t.Parallel()
	r := newCaptionsRig(t)
	r.run(t, r.service(t, captionsOpts{}))
	caps := r.capsSent()
	if len(caps) != 2 || caps[0] != 0 || caps[1] != 0 {
		t.Fatalf("caps = %v, want [0 0]: an unset key leaves the adapter's default cap", caps)
	}
	meta, ok := r.captionRep(t)
	if !ok {
		t.Fatal("no caption representation")
	}
	if _, has := meta["max_output_tokens"]; has {
		t.Fatalf("meta_json = %v, want no max_output_tokens when the key is unset", meta)
	}
}

func TestCaptionCap1230_SetCapReachesEveryRequestAndJoinsTheIdentity(t *testing.T) {
	t.Parallel()
	r := newCaptionsRig(t)
	r.run(t, r.service(t, captionsOpts{}))
	if r.vis.count() != 2 {
		t.Fatalf("vision calls = %d, want 2", r.vis.count())
	}
	doc := documentByPath(t, r.st, "news.mp4")

	// A set 4096 is its own identity: every shot is requested again under the
	// rule for cut answers, with the cap on each request.
	scanAndExpect(t, r, capOpts(4096), 4, float64(4096))

	// 512 is another identity: every shot is requested again, with the cap.
	scanAndExpect(t, r, capOpts(512), 6, float64(512))
	caps := r.capsSent()
	if caps[2] != 4096 || caps[3] != 4096 || caps[4] != 512 || caps[5] != 512 {
		t.Fatalf("caps = %v, want 4096 then 512 on the requests of each new identity", caps)
	}
	if n := r.storedUnder(t, doc.ContentHash, 512); n != 2 {
		t.Fatalf("stored answers under the 512 identity = %d, want 2", n)
	}
	if n := r.storedUnder(t, doc.ContentHash, 0); n != 2 {
		t.Fatalf("stored answers under the earlier identity = %d, want 2 (kept, unused)", n)
	}

	// Unset again: the earlier answers are still keyed, so nothing is sent,
	// and the representation is rebuilt without the cap.
	scanAndExpect(t, r, captionsOpts{}, 6, nil)
}

// scanAndExpect runs one scan with opts. It then asserts the total count of
// vision calls, that a caption representation exists, and the value of its
// meta_json max_output_tokens (nil: absent).
func scanAndExpect(t *testing.T, r *captionsRig, opts captionsOpts, wantCalls int, wantCap any) {
	t.Helper()
	r.run(t, r.service(t, opts))
	if r.vis.count() != wantCalls {
		t.Fatalf("vision calls = %d, want %d", r.vis.count(), wantCalls)
	}
	meta, ok := r.captionRep(t)
	if !ok {
		t.Fatal("no caption representation: want one after the scan")
	}
	if meta["max_output_tokens"] != wantCap {
		t.Fatalf("meta_json = %v, want max_output_tokens %v", meta, wantCap)
	}
}

func TestCaptionCap1230_CutAnswerIsAFailureNotACaption(t *testing.T) {
	t.Parallel()
	r := newCaptionsRig(t)
	r.vis.answer = func(_ int, images []model.Image) (string, error) {
		if string(images[0].Data) == "jpeg@7000" {
			return "", model.VisionAnswerCutError("OPENAI_FAILED", 512, "finish_reason=length")
		}
		return "A presenter at a desk.", nil
	}
	svc := r.service(t, capOpts(512))
	r.run(t, svc)

	doc := documentByPath(t, r.st, "news.mp4")
	if doc.Status != "ok" {
		t.Fatalf("status = %q: a cut answer must not fail the document", doc.Status)
	}
	if n := r.storedUnder(t, doc.ContentHash, 512); n != 1 {
		t.Fatalf("stored answers = %d, want only the shot that was not cut", n)
	}
	if _, ok := r.captionRep(t); ok {
		t.Fatal("a caption representation was written while a shot has no answer")
	}
	logs := r.logs.String()
	if !strings.Contains(logs, "media.captions.max_output_tokens") || !strings.Contains(logs, "4000-10000") {
		t.Fatalf("the warning must name the shot and the key to raise:\n%s", logs)
	}

	// The next scan requests the cut shot again, and only that shot.
	r.run(t, svc)
	if got := r.vis.count(); got != 3 {
		t.Fatalf("vision calls = %d, want 3: only the cut shot is requested again", got)
	}
}
