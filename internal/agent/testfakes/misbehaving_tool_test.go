package testfakes

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
)

// These are meta-tests — they verify the fixture itself before any failure-
// matrix test uses it. If the fixture silently changed semantics every
// downstream test would start lying; that's the whole point of testing
// test helpers.

func runOnce(t *testing.T, m *MisbehavingTool) (fantasy.ToolResponse, error) {
	t.Helper()
	return m.Run(context.Background(), fantasy.ToolCall{ID: "1", Name: m.ToolName, Input: "{}"})
}

func TestMisbehavingTool_ModeOK(t *testing.T) {
	m := &MisbehavingTool{ToolName: "ok_tool", Mode: ModeOK, Response: "hello"}
	resp, err := runOnce(t, m)
	if err != nil {
		t.Fatal(err)
	}
	if resp.IsError {
		t.Errorf("ModeOK should not set IsError")
	}
	if resp.Content != "hello" {
		t.Errorf("got %q", resp.Content)
	}
	if m.CallCount() != 1 {
		t.Errorf("call count = %d", m.CallCount())
	}
}

func TestMisbehavingTool_ModeReturnError(t *testing.T) {
	m := &MisbehavingTool{ToolName: "err", Mode: ModeReturnError}
	_, err := runOnce(t, m)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestMisbehavingTool_ModeIsError(t *testing.T) {
	m := &MisbehavingTool{ToolName: "is_err", Mode: ModeIsError}
	resp, err := runOnce(t, m)
	if err != nil {
		t.Fatalf("ModeIsError should return nil err, got %v", err)
	}
	if !resp.IsError {
		t.Error("expected IsError=true")
	}
}

func TestMisbehavingTool_ModePanic(t *testing.T) {
	m := &MisbehavingTool{ToolName: "boom", Mode: ModePanic}
	defer func() {
		if r := recover(); r == nil {
			t.Error("expected panic from ModePanic")
		}
	}()
	_, _ = runOnce(t, m)
}

func TestMisbehavingTool_ModeBlockForever_RespectsContext(t *testing.T) {
	m := &MisbehavingTool{ToolName: "hang", Mode: ModeBlockForever}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := m.Run(ctx, fantasy.ToolCall{})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected deadline exceeded, got %v", err)
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("blocked too long after cancel: %v", elapsed)
	}
}

func TestMisbehavingTool_ModeHugeOutput(t *testing.T) {
	m := &MisbehavingTool{ToolName: "big", Mode: ModeHugeOutput}
	resp, err := runOnce(t, m)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Content) < 10*1024*1024 {
		t.Errorf("expected >=10MB, got %d", len(resp.Content))
	}
}

func TestMisbehavingTool_ModeInvalidUTF8(t *testing.T) {
	m := &MisbehavingTool{ToolName: "bad_utf8", Mode: ModeInvalidUTF8}
	resp, err := runOnce(t, m)
	if err != nil {
		t.Fatal(err)
	}
	// We want the fixture to preserve the invalid bytes verbatim — it's
	// the loop/renderer's job to sanitise, not the fixture's.
	if !strings.ContainsRune(resp.Content, 0xfffd) && !containsByte(resp.Content, 0xff) {
		t.Errorf("expected invalid bytes or replacement rune in content")
	}
}

func TestMisbehavingTool_ModeANSIFlood(t *testing.T) {
	m := &MisbehavingTool{ToolName: "ansi", Mode: ModeANSIFlood}
	resp, err := runOnce(t, m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Content, "\x1b[31m") {
		t.Errorf("expected ANSI escape in content")
	}
}

func TestMisbehavingTool_ModeSucceedAfter(t *testing.T) {
	m := &MisbehavingTool{
		ToolName:      "flake",
		Mode:          ModeSucceedAfter,
		SucceedAfterN: 2,
		Response:      "finally",
	}
	if _, err := runOnce(t, m); err == nil {
		t.Errorf("call 1 should fail")
	}
	if _, err := runOnce(t, m); err == nil {
		t.Errorf("call 2 should fail")
	}
	resp, err := runOnce(t, m)
	if err != nil {
		t.Fatalf("call 3 should succeed, got %v", err)
	}
	if resp.Content != "finally" {
		t.Errorf("got %q", resp.Content)
	}
	if m.CallCount() != 3 {
		t.Errorf("call count %d", m.CallCount())
	}
}

func containsByte(s string, b byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return true
		}
	}
	return false
}
