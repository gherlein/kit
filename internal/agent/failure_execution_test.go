package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"

	"github.com/mark3labs/kit/internal/agent/testfakes"
)

// These tests exercise the tool-call failure path end-to-end through the
// recoverTool / timeoutTool wrappers applied by wrapToolsForRobustness.
// Agent-level LLM integration tests (driving the full loop with a fake
// LanguageModel) live in failure_resolution_test.go once the FakeLLM
// fixture is ready. Here we assert the wrappers plus fixture together
// satisfy the contract: tool panics/timeouts/errors become tool-error
// responses instead of propagating up and abandoning the turn.
//
// Mapping to agent-testing-plan.md §2:
//   - TestLoop_ToolPanics_Recovered          → B3
//   - TestLoop_ToolTimeout_ErrorResponse      → B4
//   - TestLoop_ToolReturnsError_Surfaced      → B1
//   - TestLoop_ToolIsErrorPassesThrough       → B2
//   - TestLoop_ToolHugeOutput_NotRejected     → B6 (wrapper doesn't cap;
//                                                   capping is a separate
//                                                   concern, tracked in
//                                                   deferred.md.)

func TestLoop_ToolPanics_Recovered(t *testing.T) {
	tool := &testfakes.MisbehavingTool{
		ToolName: "panicker",
		Mode:     testfakes.ModePanic,
	}
	wrapped := wrapToolsForRobustness([]fantasy.AgentTool{tool}, time.Second, 0)[0]

	resp, err := wrapped.Run(context.Background(), fantasy.ToolCall{ID: "1", Name: "panicker"})
	if err != nil {
		t.Fatalf("panic should be recovered; got err=%v", err)
	}
	if !resp.IsError {
		t.Errorf("expected IsError=true, got %+v", resp)
	}
	if !strings.Contains(resp.Content, "panicker") {
		t.Errorf("expected tool name in recovered error, got %q", resp.Content)
	}
	// Critical contract: the tool was invoked; the wrapper didn't short-
	// circuit before calling the inner tool. The test is about recovery,
	// not about skipping.
	if tool.CallCount() != 1 {
		t.Errorf("expected 1 call, got %d", tool.CallCount())
	}
}

func TestLoop_ToolTimeout_ErrorResponse(t *testing.T) {
	tool := &testfakes.MisbehavingTool{
		ToolName: "hang",
		Mode:     testfakes.ModeBlockForever,
	}
	wrapped := wrapToolsForRobustness([]fantasy.AgentTool{tool}, 50*time.Millisecond, 0)[0]

	resp, err := wrapped.Run(context.Background(), fantasy.ToolCall{ID: "1", Name: "hang"})
	if err != nil {
		t.Fatalf("timeout should be converted to error response, got err=%v", err)
	}
	if !resp.IsError {
		t.Errorf("expected IsError=true on timeout")
	}
	if !strings.Contains(resp.Content, "timed out") || !strings.Contains(resp.Content, "hang") {
		t.Errorf("expected 'timed out' + tool name, got %q", resp.Content)
	}
}

func TestLoop_ToolReturnsError_Surfaced(t *testing.T) {
	tool := &testfakes.MisbehavingTool{
		ToolName: "err_tool",
		Mode:     testfakes.ModeReturnError,
	}
	wrapped := wrapToolsForRobustness([]fantasy.AgentTool{tool}, time.Second, 0)[0]

	_, err := wrapped.Run(context.Background(), fantasy.ToolCall{ID: "1", Name: "err_tool"})
	// The wrapper passes plain errors through — the fantasy loop converts
	// them into tool_result messages for the LLM. We assert the error is
	// not swallowed.
	if err == nil {
		t.Fatal("expected tool's error to be returned")
	}
	if !strings.Contains(err.Error(), "err_tool") {
		t.Errorf("expected tool name in error, got %q", err.Error())
	}
}

func TestLoop_ToolIsErrorPassesThrough(t *testing.T) {
	tool := &testfakes.MisbehavingTool{
		ToolName: "is_err_tool",
		Mode:     testfakes.ModeIsError,
	}
	wrapped := wrapToolsForRobustness([]fantasy.AgentTool{tool}, time.Second, 0)[0]

	resp, err := wrapped.Run(context.Background(), fantasy.ToolCall{ID: "1", Name: "is_err_tool"})
	if err != nil {
		t.Fatalf("IsError path should return nil error, got %v", err)
	}
	if !resp.IsError {
		t.Errorf("expected IsError=true to propagate through wrappers")
	}
}

func TestLoop_ToolHugeOutput_NotRejected(t *testing.T) {
	tool := &testfakes.MisbehavingTool{
		ToolName: "huge",
		Mode:     testfakes.ModeHugeOutput,
	}
	wrapped := wrapToolsForRobustness([]fantasy.AgentTool{tool}, 10*time.Second, 0)[0]

	resp, err := wrapped.Run(context.Background(), fantasy.ToolCall{ID: "1", Name: "huge"})
	if err != nil {
		t.Fatalf("unexpected error on huge output: %v", err)
	}
	// The wrappers don't truncate; they trust the loop / transport to
	// handle size. This asserts they don't *reject* large outputs.
	if len(resp.Content) < 1024*1024 {
		t.Errorf("expected large output, got %d bytes", len(resp.Content))
	}
}

// TestLoop_ParentCancelDuringTool_Propagates confirms that cancelling the
// parent context during a tool call propagates up as context.Canceled,
// so the agent loop can end the turn cleanly rather than having the
// timeout wrapper silently swallow the cancel as a deadline.
func TestLoop_ParentCancelDuringTool_Propagates(t *testing.T) {
	tool := &testfakes.MisbehavingTool{
		ToolName: "wait",
		Mode:     testfakes.ModeBlockForever,
	}
	wrapped := wrapToolsForRobustness([]fantasy.AgentTool{tool}, 10*time.Second, 0)[0]

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err := wrapped.Run(ctx, fantasy.ToolCall{ID: "1", Name: "wait"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}
}
