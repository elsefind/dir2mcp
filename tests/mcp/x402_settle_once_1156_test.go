package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elsefind/dir2mcp/internal/mcp"
	"github.com/elsefind/dir2mcp/internal/store"
	"github.com/elsefind/dir2mcp/internal/x402"
	"github.com/elsefind/dir2mcp/tests/testutil"
)

// Issue #1156. The adapter spec makes a terminal settlement failure durable: "an
// idempotent retry MUST resolve to that same terminal outcome rather than a
// fresh charge". The cached outcome stayed pending instead, so an identical
// retry called Settle again. A transient failure is the opposite case: the same
// (nonce, request) pair must stay retryable.

const (
	settleOK1156       = `{"success":true,"transaction":"tx-1","network":"eip155:8453"}`
	settleRefused1156  = `{"success":false,"errorReason":"insufficient_funds","transaction":"","network":"eip155:8453"}`
	settleNoFields1156 = `{"success":false,"errorReason":"settlement_rejected"}`
)

type settleRig1156 struct {
	fac       *facilitatorStub
	retriever *countingSearchRetriever
	url       string
	session   string
	sig       string
}

func newSettleRig1156(t *testing.T, statuses []int, bodies []string, opts ...mcp.ServerOption) *settleRig1156 {
	t.Helper()
	fac := newFacilitatorStub(t)
	fac.settleStatuses = statuses
	fac.settleBodies = bodies
	facServer := httptest.NewServer(fac)
	t.Cleanup(facServer.Close)

	rig := &settleRig1156{fac: fac, retriever: &countingSearchRetriever{}, sig: noncePaymentSignature(t, "0x"+strings.Repeat("ab", 32))}
	rig.serve(t, facServer.URL, opts...)
	return rig
}

func (r *settleRig1156) serve(t *testing.T, facURL string, opts ...mcp.ServerOption) {
	t.Helper()
	cfg := x402EnabledTestConfig("https://resource.example.com")
	cfg.AuthMode = "none"
	cfg.X402.FacilitatorURL = facURL
	server := httptest.NewServer(mcp.NewServer(cfg, r.retriever, opts...).Handler())
	t.Cleanup(server.Close)
	r.url = server.URL + cfg.MCPPath
	r.session = initializeSession(t, r.url)
}

type settleReply1156 struct {
	status    int
	code      string
	message   string
	retryable bool
	challenge string
	receipt   string
}

func (r *settleRig1156) call(t *testing.T, query string) settleReply1156 {
	t.Helper()
	resp := postRPCWithHeaders(t, r.url, r.session, searchCallBody(1156, query), map[string]string{"PAYMENT-SIGNATURE": r.sig})
	defer func() { _ = resp.Body.Close() }()
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Data    struct {
				Code      string `json:"code"`
				Retryable bool   `json:"retryable"`
			} `json:"data"`
		} `json:"error"`
	}
	raw := readAllBytes(t, resp.Body)
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Errorf("decode response: %v body=%s", err, raw)
	}
	return settleReply1156{
		status:    resp.StatusCode,
		code:      envelope.Error.Data.Code,
		message:   envelope.Error.Message,
		retryable: envelope.Error.Data.Retryable,
		challenge: resp.Header.Get("PAYMENT-REQUIRED"),
		receipt:   resp.Header.Get("PAYMENT-RESPONSE"),
	}
}

func assertTerminalSettleReply1156(t *testing.T, got settleReply1156) {
	t.Helper()
	if got.status != http.StatusPaymentRequired || got.code != "PAYMENT_SETTLEMENT_FAILED" || got.retryable {
		t.Fatalf("reply=%+v want 402 PAYMENT_SETTLEMENT_FAILED retryable=false", got)
	}
	if got.challenge == "" {
		t.Fatal("a terminal settlement failure must carry the PAYMENT-REQUIRED challenge")
	}
	if got.receipt != "" {
		t.Fatalf("a failed settlement must not carry a PAYMENT-RESPONSE, got %q", got.receipt)
	}
}

func (r *settleRig1156) assertCalls(t *testing.T, verify, search, settle int64) {
	t.Helper()
	if v, e, s := r.fac.verifyCalls.Load(), r.retriever.searchCalls.Load(), r.fac.settleCalls.Load(); v != verify || e != search || s != settle {
		t.Fatalf("verify/execute/settle=%d/%d/%d want=%d/%d/%d", v, e, s, verify, search, settle)
	}
}

// Every stub below would accept the second settlement, so a retry that reaches
// the facilitator is a fresh charge and not only an extra request.
func TestX402SettleOnce1156_TerminalFailureIsReplayed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"success false":                         {http.StatusOK, settleRefused1156},
		"success false without optional fields": {http.StatusOK, settleNoFields1156},
		"bad request":                           {http.StatusBadRequest, `{"message":"invalid payment payload"}`},
		"unprocessable":                         {http.StatusUnprocessableEntity, `{"message":"requirements mismatch"}`},
		"client error with an error reason":     {http.StatusPaymentRequired, `{"success":false,"errorReason":"insufficient_funds"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newSettleRig1156(t, []int{tc.status, http.StatusOK}, []string{tc.body, settleOK1156})
			first := rig.call(t, "foo")
			assertTerminalSettleReply1156(t, first)
			for i := 0; i < 2; i++ {
				if retry := rig.call(t, "foo"); retry != first {
					t.Fatalf("retry %d resolved to a different outcome\n got: %+v\nwant: %+v", i+1, retry, first)
				}
			}
			rig.assertCalls(t, 1, 1, 1)
		})
	}
}

// These failures say nothing final about the payment. A retry must settle again
// and must not execute the tool again.
func TestX402SettleOnce1156_NonTerminalFailureStaysRetryable(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"5xx":                                 {http.StatusServiceUnavailable, `{"message":"settlement unavailable"}`},
		"5xx that mentions invalid":           {http.StatusBadGateway, `{"message":"invalid upstream response"}`},
		"5xx with an error reason":            {http.StatusInternalServerError, `{"success":false,"errorReason":"invalid_exact_evm_failed_to_get_receipt"}`},
		"rate limit":                          {http.StatusTooManyRequests, `{"message":"request rejected"}`},
		"facilitator credentials":             {http.StatusUnauthorized, `{"message":"unauthorized"}`},
		"unreadable answer":                   {http.StatusOK, `not json`},
		"success true without a transaction":  {http.StatusOK, `{"success":true}`},
		"answer without a settlement verdict": {http.StatusOK, `{"transaction":"tx-1","network":"eip155:8453"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newSettleRig1156(t, []int{tc.status, http.StatusOK}, []string{tc.body, settleOK1156})
			if first := rig.call(t, "foo"); first.status == http.StatusOK {
				t.Fatalf("first call reply=%+v want a failure", first)
			}
			if retry := rig.call(t, "foo"); retry.status != http.StatusOK || retry.receipt == "" {
				t.Fatalf("retry reply=%+v want 200 with a PAYMENT-RESPONSE", retry)
			}
			rig.assertCalls(t, 1, 1, 2)
		})
	}
}

// The retry path settles through its own request, so its terminal failure must
// be recorded too.
func TestX402SettleOnce1156_TerminalFailureOnRetryIsReplayed(t *testing.T) {
	t.Parallel()
	rig := newSettleRig1156(t,
		[]int{http.StatusServiceUnavailable, http.StatusOK, http.StatusOK},
		[]string{`{"message":"outage"}`, settleRefused1156, settleOK1156})
	if first := rig.call(t, "foo"); first.status != http.StatusServiceUnavailable || !first.retryable {
		t.Fatalf("first reply=%+v want a retryable 503", first)
	}
	second := rig.call(t, "foo")
	assertTerminalSettleReply1156(t, second)
	if third := rig.call(t, "foo"); third != second {
		t.Fatalf("third reply=%+v want=%+v", third, second)
	}
	rig.assertCalls(t, 1, 1, 2)
}

func TestX402SettleOnce1156_TerminalFailureStillBindsTheNonce(t *testing.T) {
	t.Parallel()
	rig := newSettleRig1156(t, []int{http.StatusOK}, []string{settleRefused1156, settleOK1156})
	assertTerminalSettleReply1156(t, rig.call(t, "foo"))
	if other := rig.call(t, "bar"); other.status != http.StatusPaymentRequired || other.code != "PAYMENT_INVALID" {
		t.Fatalf("different request with the same nonce: reply=%+v want 402 PAYMENT_INVALID", other)
	}
	rig.assertCalls(t, 1, 1, 1)
}

func TestX402SettleOnce1156_TerminalFailureSurvivesRestart(t *testing.T) {
	t.Parallel()
	st := store.NewSQLiteStore(filepath.Join(testutil.TempDir(t), "meta.sqlite"))
	if err := st.Init(context.Background()); err != nil {
		t.Fatalf("Init store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	rig := newSettleRig1156(t, []int{http.StatusOK}, []string{settleRefused1156, settleOK1156}, mcp.WithStore(st))
	first := rig.call(t, "foo")
	assertTerminalSettleReply1156(t, first)

	// A second server on the same store. Its facilitator is the same stub.
	facServer := httptest.NewServer(rig.fac)
	t.Cleanup(facServer.Close)
	rig.serve(t, facServer.URL, mcp.WithStore(st))
	if retry := rig.call(t, "foo"); retry != first {
		t.Fatalf("retry after restart=%+v want=%+v", retry, first)
	}
	rig.assertCalls(t, 1, 1, 1)
}

func TestX402SettleOnce1156_ConcurrentIdenticalRequestsSettleOnce(t *testing.T) {
	t.Parallel()
	rig := newSettleRig1156(t, []int{http.StatusOK}, []string{settleRefused1156, settleOK1156})
	const n = 8
	replies := make([]settleReply1156, n)
	var wg sync.WaitGroup
	for i := range replies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies[i] = rig.call(t, "foo")
		}()
	}
	wg.Wait()
	for i, got := range replies {
		if got != replies[0] {
			t.Fatalf("reply %d=%+v want=%+v", i, got, replies[0])
		}
	}
	assertTerminalSettleReply1156(t, replies[0])
	rig.assertCalls(t, 1, 1, 1)
}

// gatedSettleClient holds the first settlement open, so a cancellation can
// arrive while it is in flight, and then refuses it. A later settlement would
// succeed.
type gatedSettleClient struct {
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int64
}

func (c *gatedSettleClient) Verify(context.Context, string, x402.Requirement) (json.RawMessage, error) {
	return json.RawMessage(`{"isValid":true}`), nil
}

func (c *gatedSettleClient) Settle(ctx context.Context, _ string, _ x402.Requirement) (json.RawMessage, error) {
	if c.calls.Add(1) > 1 {
		return json.RawMessage(settleOK1156), nil
	}
	close(c.entered)
	select {
	case <-c.release:
		return json.RawMessage(settleRefused1156), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// The client cancels and disconnects during settlement. The refusal still has to
// be recorded, or the next identical request settles again.
func TestX402SettleOnce1156_CancelDuringSettlementStillRecordsTheFailure(t *testing.T) {
	t.Parallel()
	client := &gatedSettleClient{entered: make(chan struct{}), release: make(chan struct{})}
	rig := newSettleRig1156(t, nil, nil, mcp.WithX402Client(client))

	ctx, abandon := context.WithCancel(context.Background())
	defer abandon()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rig.url, strings.NewReader(searchCallBody(1156, "foo")))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("MCP-Session-Id", rig.session)
	req.Header.Set("PAYMENT-SIGNATURE", rig.sig)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	select {
	case <-client.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("settlement never started")
	}
	cancelResp := postRPC(t, rig.url, rig.session, fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d}}`, 1156))
	_ = cancelResp.Body.Close()
	abandon()
	<-done
	close(client.release)

	// The retry waits on the per-key lock until the abandoned request finishes.
	assertTerminalSettleReply1156(t, rig.call(t, "foo"))
	if n := client.calls.Load(); n != 1 {
		t.Fatalf("settle calls=%d want=1", n)
	}
	if n := rig.retriever.searchCalls.Load(); n != 1 {
		t.Fatalf("search calls=%d want=1", n)
	}
}
