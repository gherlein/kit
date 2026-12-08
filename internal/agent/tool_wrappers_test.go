package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
)

// fakeTool implements fantasy.AgentTool with an injectable Run behavior.
// Used by the wrapper tests. Lives alongside the tests (not in testfakes)
// so the tests that validate the wrappers themselves don't depend on
// fixtures that the wrappers protect.
type fakeTool struct {
	name     string
	run      func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error)
	provOpts fantasy.ProviderOptions
}

func (f *fakeTool) Info() fantasy.ToolInfo { return fantasy.ToolInfo{Name: f.name} }
func (f *fakeTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	return f.run(ctx, call)
}
func (f *fakeTool) ProviderOptions() fantasy.ProviderOptions        { return f.provOpts }
func (f *fakeTool) SetProviderOptions(opts fantasy.ProviderOptions) { f.provOpts = opts }

func TestRecoverTool_CatchesPanicAndReturnsErrorResponse(t *testing.T) {
	inner := &fakeTool{
		name: "exploder",
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			panic("boom")
		},
	}
	wrapped := recoverTool(inner)

	resp, err := wrapped.Run(context.Background(), fantasy.ToolCall{})
	if err != nil {
		t.Fatalf("expected nil error (panic should be converted to error response), got %v", err)
	}
	if !resp.IsError {
		t.Fatalf("expected IsError=true, got %+v", resp)
	}
	text := resp.Content
	if !strings.Contains(text, "exploder") || !strings.Contains(text, "boom") {
		t.Errorf("expected error text to contain tool name and panic value, got: %q", text)
	}
}

func TestRecoverTool_PassesSuccessfulResponsesThrough(t *testing.T) {
	want := fantasy.NewTextResponse("ok")
	inner := &fakeTool{
		name: "fine",
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return want, nil
		},
	}
	wrapped := recoverTool(inner)
	got, err := wrapped.Run(context.Background(), fantasy.ToolCall{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.IsError {
		t.Errorf("IsError should be false on success")
	}
}

func TestRecoverTool_PassesErrorReturnsThrough(t *testing.T) {
	wantErr := errors.New("some tool error")
	inner := &fakeTool{
		name: "errors",
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.ToolResponse{}, wantErr
		},
	}
	wrapped := recoverTool(inner)
	_, err := wrapped.Run(context.Background(), fantasy.ToolCall{})
	if !errors.Is(err, wantErr) {
		t.Errorf("expected %v to be preserved by recoverTool, got %v", wantErr, err)
	}
}

func TestTimeoutTool_ReturnsErrorResponseOnDeadline(t *testing.T) {
	inner := &fakeTool{
		name: "slow",
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			select {
			case <-time.After(2 * time.Second):
				return fantasy.NewTextResponse("too late"), nil
			case <-ctx.Done():
				return fantasy.ToolResponse{}, ctx.Err()
			}
		},
	}
	wrapped := timeoutTool(inner, 50*time.Millisecond)

	start := time.Now()
	resp, err := wrapped.Run(context.Background(), fantasy.ToolCall{})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("deadline should be converted to error response, got %v", err)
	}
	if !resp.IsError {
		t.Errorf("expected IsError=true on timeout, got %+v", resp)
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("timeout wrapper should return quickly after deadline, took %v", elapsed)
	}
	text := resp.Content
	if !strings.Contains(text, "timed out") || !strings.Contains(text, "slow") {
		t.Errorf("expected 'timed out' and tool name in error, got %q", text)
	}
}

func TestTimeoutTool_PropagatesParentCancellation(t *testing.T) {
	inner := &fakeTool{
		name: "slow",
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			select {
			case <-time.After(2 * time.Second):
				return fantasy.NewTextResponse("never"), nil
			case <-ctx.Done():
				return fantasy.ToolResponse{}, ctx.Err()
			}
		},
	}
	wrapped := timeoutTool(inner, 5*time.Second)

	parent, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err := wrapped.Run(parent, fantasy.ToolCall{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected parent cancellation to propagate, got %v", err)
	}
}

func TestTimeoutTool_ZeroDisablesWrapper(t *testing.T) {
	inner := &fakeTool{
		name: "fast",
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("ok"), nil
		},
	}
	// Zero timeout should return the inner tool unchanged.
	if got := timeoutTool(inner, 0); got != fantasy.AgentTool(inner) {
		t.Errorf("timeoutTool with 0 should return inner unchanged")
	}
}

func TestWrapToolsForRobustness_AppliesBothWrappers(t *testing.T) {
	panicker := &fakeTool{
		name: "panicker",
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			panic("runtime mishap")
		},
	}
	slow := &fakeTool{
		name: "slow",
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			<-ctx.Done()
			return fantasy.ToolResponse{}, ctx.Err()
		},
	}

	wrapped := wrapToolsForRobustness([]fantasy.AgentTool{panicker, slow}, 50*time.Millisecond, 0)
	if len(wrapped) != 2 {
		t.Fatalf("expected 2 wrapped tools, got %d", len(wrapped))
	}

	// Panic path still recovers.
	resp, err := wrapped[0].Run(context.Background(), fantasy.ToolCall{})
	if err != nil {
		t.Errorf("panic should be recovered, got err=%v", err)
	}
	if !resp.IsError {
		t.Errorf("panic should yield IsError=true")
	}

	// Timeout path still fires.
	resp2, err2 := wrapped[1].Run(context.Background(), fantasy.ToolCall{})
	if err2 != nil {
		t.Errorf("timeout should be converted to error response, got err=%v", err2)
	}
	if !resp2.IsError {
		t.Errorf("timeout should yield IsError=true")
	}
}
