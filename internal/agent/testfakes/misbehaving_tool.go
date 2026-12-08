// Package testfakes provides reusable fixtures for agent-loop tests:
// a scriptable fake LLM driver, a tool with injectable failure modes,
// and helpers for asserting on the tool-call/result contract.
//
// Tests under internal/agent, internal/app, internal/ui, and pkg/kit can
// all import this package. Fixtures here are intentionally minimal —
// each one exercises a single concern.
package testfakes

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
)

// Mode selects the failure mode for a MisbehavingTool.
// New modes should be added here rather than by creating parallel tool types;
// keeping them all in one type makes it trivial to swap behaviors in tests.
type Mode int

const (
	// ModeOK returns a successful text response.
	ModeOK Mode = iota
	// ModeReturnError returns a non-nil error with no response.
	ModeReturnError
	// ModeIsError returns IsError=true via NewTextErrorResponse.
	ModeIsError
	// ModePanic panics with a predictable value.
	ModePanic
	// ModeBlockForever blocks until ctx.Done() or the test times out.
	ModeBlockForever
	// ModeHugeOutput returns ~10 MB of 'A' characters.
	ModeHugeOutput
	// ModeInvalidUTF8 returns a payload containing a lone surrogate.
	ModeInvalidUTF8
	// ModeANSIFlood returns a payload full of ANSI escape sequences.
	ModeANSIFlood
	// ModeSucceedAfter returns error until the Nth call, then succeeds.
	// Used to simulate transient MCP failures + retry.
	ModeSucceedAfter
)

// MisbehavingTool is a fantasy.AgentTool with an injectable failure mode.
// Exactly one tool type covers the entire Category B of the failure
// matrix — new modes add rows without adding types.
type MisbehavingTool struct {
	ToolName string
	Mode     Mode

	// Delay is inserted before the tool produces its result. Useful for
	// cancellation and timeout tests; set to 0 for immediate return.
	Delay time.Duration

	// SucceedAfterN is used with ModeSucceedAfter. The tool fails the
	// first SucceedAfterN calls, then succeeds forever after.
	SucceedAfterN int

	// Response is the exact text returned for ModeOK (or for the success
	// portion of ModeSucceedAfter). Defaults to "ok" if empty.
	Response string

	// CallLog records every call the tool received. Tests read this to
	// assert how many times and with what args the loop invoked the tool.
	mu       sync.Mutex
	callLog  []fantasy.ToolCall
	provOpts fantasy.ProviderOptions
}

// Info implements fantasy.AgentTool. The schema is permissive (object with
// no required fields) so any arguments the fake LLM produces are accepted.
func (m *MisbehavingTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{
		Name:        m.ToolName,
		Description: "test tool with injectable failure modes",
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}
}

// ProviderOptions implements fantasy.AgentTool.
func (m *MisbehavingTool) ProviderOptions() fantasy.ProviderOptions { return m.provOpts }

// SetProviderOptions implements fantasy.AgentTool.
func (m *MisbehavingTool) SetProviderOptions(opts fantasy.ProviderOptions) { m.provOpts = opts }

// Calls returns a snapshot of every ToolCall the tool has received.
func (m *MisbehavingTool) Calls() []fantasy.ToolCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]fantasy.ToolCall, len(m.callLog))
	copy(out, m.callLog)
	return out
}

// CallCount is a convenience for assertions in loop tests.
func (m *MisbehavingTool) CallCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.callLog)
}

// Run dispatches based on Mode.
func (m *MisbehavingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	m.mu.Lock()
	m.callLog = append(m.callLog, call)
	callNum := len(m.callLog)
	m.mu.Unlock()

	if m.Delay > 0 {
		select {
		case <-time.After(m.Delay):
		case <-ctx.Done():
			return fantasy.ToolResponse{}, ctx.Err()
		}
	}

	response := m.Response
	if response == "" {
		response = "ok"
	}

	switch m.Mode {
	case ModeOK:
		return fantasy.NewTextResponse(response), nil

	case ModeReturnError:
		return fantasy.ToolResponse{}, fmt.Errorf("tool %q returned error (call %d)", m.ToolName, callNum)

	case ModeIsError:
		return fantasy.NewTextErrorResponse(
			fmt.Sprintf("tool %q is reporting IsError=true (call %d)", m.ToolName, callNum)), nil

	case ModePanic:
		panic(fmt.Sprintf("MisbehavingTool %q panicked deliberately (call %d)", m.ToolName, callNum))

	case ModeBlockForever:
		<-ctx.Done()
		return fantasy.ToolResponse{}, ctx.Err()

	case ModeHugeOutput:
		// 10 MB of 'A'. Used to stress truncation / context-budget paths.
		const tenMB = 10 * 1024 * 1024
		return fantasy.NewTextResponse(strings.Repeat("A", tenMB)), nil

	case ModeInvalidUTF8:
		// 0xff,0xfe isn't valid UTF-8; include a 0x00 too. The loop must
		// sanitise on the way out without losing the fact that an error
		// payload was produced.
		raw := []byte{0xff, 0xfe, 0x00, 'x', 0xff}
		return fantasy.NewTextResponse(string(raw)), nil

	case ModeANSIFlood:
		// Alternating red/green with cursor moves, a bell character, and a
		// stray ESC. Tests that rendering sanitises and that Raw() returns
		// the original so downstream tooling can decide what to do.
		return fantasy.NewTextResponse("\x1b[31mredtext\x1b[0m\x07\x1b[2A\x1b[32mgreentext\x1b[0m"), nil

	case ModeSucceedAfter:
		if callNum <= m.SucceedAfterN {
			return fantasy.ToolResponse{}, fmt.Errorf(
				"transient failure (call %d of %d before success)",
				callNum, m.SucceedAfterN)
		}
		return fantasy.NewTextResponse(response), nil

	default:
		return fantasy.ToolResponse{}, fmt.Errorf("unknown MisbehavingTool mode %d", m.Mode)
	}
}
