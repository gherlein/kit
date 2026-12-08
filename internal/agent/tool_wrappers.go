package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/log"
)

// DefaultToolTimeout is used when AgentConfig.ToolTimeout is zero.
// 5 minutes matches the longest reasonable single tool operation
// (large subagent runs, slow bash scripts). Long enough to avoid
// false positives, short enough to keep a frozen loop out of the user's way.
const DefaultToolTimeout = 5 * time.Minute

// DefaultToolOutputCap bounds the size of a single tool's Content result.
// A runaway bash command or MCP tool returning a gigabyte of data would
// otherwise flood the LLM's context window and the scrollback viewport.
// 256 KiB is large enough for typical diffs, file reads, and command
// output while keeping accidents survivable. Callers that need more
// can set AgentConfig.ToolOutputCap explicitly; zero disables the cap.
const DefaultToolOutputCap = 256 * 1024

// truncationMarker is appended to oversized tool responses so the LLM
// (and any user reading the transcript) sees that content was clipped
// and can re-invoke with narrower parameters.
const truncationMarker = "\n\n[...tool output truncated; " +
	"re-run with narrower parameters for the full result...]"

// wrappedTool adapts any fantasy.AgentTool by delegating the interface
// methods and substituting a custom Run implementation. Used by the
// recoverTool / timeoutTool wrappers below.
type wrappedTool struct {
	inner fantasy.AgentTool
	run   func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error)
}

func (w *wrappedTool) Info() fantasy.ToolInfo                          { return w.inner.Info() }
func (w *wrappedTool) ProviderOptions() fantasy.ProviderOptions        { return w.inner.ProviderOptions() }
func (w *wrappedTool) SetProviderOptions(opts fantasy.ProviderOptions) { w.inner.SetProviderOptions(opts) }
func (w *wrappedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	return w.run(ctx, call)
}

// recoverTool wraps a tool so that any panic in Run is converted to a
// fantasy.ToolResponse with IsError=true. The agent loop continues; the
// LLM sees the panic message and can react (retry with different args,
// try a different tool, or explain the failure to the user).
//
// Without this wrapper a panic in any tool would crash the entire kit
// process, the user would lose their conversation, and they'd have
// nothing to file a bug report with. Issue #8 is the canonical motivating
// example — a failed tool call should never take the whole UI down.
func recoverTool(t fantasy.AgentTool) fantasy.AgentTool {
	toolName := t.Info().Name
	return &wrappedTool{
		inner: t,
		run: func(ctx context.Context, call fantasy.ToolCall) (resp fantasy.ToolResponse, err error) {
			defer func() {
				if r := recover(); r != nil {
					// Intentionally no debug.Stack() here: Go stack
					// traces can include caller argument values, which
					// for tool calls means user prompts, MCP auth
					// credentials, and similar. The panic value and
					// tool name are enough for a bug report; anyone
					// who needs the stack can reproduce under delve.
					log.Error("tool panic recovered",
						"tool", toolName,
						"panic", r)
					resp = fantasy.NewTextErrorResponse(
						fmt.Sprintf("tool %q panicked: %v", toolName, r))
					err = nil
				}
			}()
			return t.Run(ctx, call)
		},
	}
}

// timeoutTool wraps a tool with a per-call deadline. When the deadline
// fires before the tool returns, the caller sees a tool-error response
// with a clear "timed out after N" message. The loop continues.
//
// timeout<=0 disables the wrapper (returns the inner tool unchanged).
func timeoutTool(t fantasy.AgentTool, timeout time.Duration) fantasy.AgentTool {
	if timeout <= 0 {
		return t
	}
	toolName := t.Info().Name
	return &wrappedTool{
		inner: t,
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			// If caller already has a shorter deadline, WithTimeout honors it.
			callCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			type result struct {
				resp fantasy.ToolResponse
				err  error
			}
			done := make(chan result, 1)
			go func() {
				defer func() {
					if r := recover(); r != nil {
						// recoverTool should have caught this already, but if
						// the wrappers are stacked the other way or this is
						// used standalone, don't let the goroutine leak the panic.
						done <- result{
							resp: fantasy.NewTextErrorResponse(
								fmt.Sprintf("tool %q panicked during timeout wrapper: %v", toolName, r)),
						}
					}
				}()
				resp, err := t.Run(callCtx, call)
				done <- result{resp: resp, err: err}
			}()

			select {
			case r := <-done:
				return r.resp, r.err
			case <-callCtx.Done():
				// Context deadline or parent-context cancel. If the parent
				// cancelled, propagate the cancel error so the loop can
				// decide to stop the turn. If the deadline fired, return
				// an error response so the loop continues.
				if errors.Is(callCtx.Err(), context.DeadlineExceeded) && !errors.Is(ctx.Err(), context.Canceled) {
					return fantasy.NewTextErrorResponse(
						fmt.Sprintf("tool %q timed out after %s", toolName, timeout)), nil
				}
				return fantasy.ToolResponse{}, ctx.Err()
			}
		},
	}
}

// capOutputTool wraps a tool so that its text Content field is bounded
// to cap bytes. Oversized content is truncated with a visible marker;
// IsError and binary Data are left untouched (binary tool output has
// its own size semantics). A cap <= 0 disables truncation.
func capOutputTool(t fantasy.AgentTool, cap int) fantasy.AgentTool {
	if cap <= 0 {
		return t
	}
	return &wrappedTool{
		inner: t,
		run: func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			resp, err := t.Run(ctx, call)
			if err != nil {
				return resp, err
			}
			if len(resp.Content) > cap {
				resp.Content = resp.Content[:cap] + truncationMarker
			}
			return resp, nil
		},
	}
}

// wrapToolsForRobustness applies recoverTool and timeoutTool to every tool
// in the slice. Two recover sites are deliberate:
//
//  1. The inner goroutine inside timeoutTool has its own defer/recover so
//     a panic there cannot leak as an unhandled goroutine panic (which
//     would crash the process regardless of any outer recover).
//  2. The outer recoverTool catches panics raised on the *caller's*
//     goroutine — the code path when timeoutTool is absent (timeout=0)
//     or when the inner tool completes faster than the scheduler can
//     preempt, and `done <- result` is received synchronously.
//
// Both are needed; neither alone covers the other.
//
// outputCap bounds the size of each tool's text Content; <=0 disables it.
func wrapToolsForRobustness(tools []fantasy.AgentTool, timeout time.Duration, outputCap int) []fantasy.AgentTool {
	out := make([]fantasy.AgentTool, len(tools))
	for i, t := range tools {
		// Order: cap is inner-most so recover/timeout wrap the already-
		// truncated response. Timeout next so the cap never runs when we
		// gave up on the tool. Recover outermost — see doc comment above.
		out[i] = recoverTool(timeoutTool(capOutputTool(t, outputCap), timeout))
	}
	return out
}
