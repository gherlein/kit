package ui

import (
	"strings"
	"testing"
)

// Tests for /copy-last — the slash command that yanks scrollback items to
// the clipboard. Maps to agent-testing-plan.md §5 Category E row E2 and to
// fix-issue8.md fix (1). If this test fails, the user's recovery path for
// issue #8 is broken.
//
// These tests drive handleCopyLastCommand directly rather than through the
// slash-command dispatcher so they don't need a full tea.Program. The
// slash-command routing is trivially tested by reading commands.go.

func newTestModelWithMessages(items ...MessageItem) *AppModel {
	m := &AppModel{
		messages: append([]MessageItem{}, items...),
	}
	// Provide a bare-minimum renderer so printSystemMessage doesn't panic.
	// printSystemMessage uses m.renderer.RenderSystemMessage which would
	// require initialisation we don't need for these assertions — so we
	// stub it by overriding printSystemMessage via a closure... actually
	// simpler: call renderer directly.
	m.renderer = newMessageRenderer(80, false)
	return m
}

func item(role, raw string) MessageItem {
	return NewStyledMessageItem("id-"+role, role, raw, raw)
}

func TestCopyLast_NoArg_SkipsUserSelectsMostRecentNonUser(t *testing.T) {
	m := newTestModelWithMessages(
		item("user", "first user"),
		item("assistant", "old assistant"),
		item("user", "second user"),
		item("assistant", "latest assistant"),
		item("user", "newest user"),
	)

	cmd := m.handleCopyLastCommand("")
	if cmd == nil {
		t.Fatal("expected a non-nil tea.Cmd from CopyToClipboard")
	}
	// System message identifies the picked role and byte count.
	// "latest assistant" = 16 bytes — unambiguously identifies which
	// assistant message was selected.
	assertLastSystemContains(t, m, "assistant")
	assertLastSystemContains(t, m, "16 bytes")
}

func TestCopyLast_FilterToolRole(t *testing.T) {
	m := newTestModelWithMessages(
		item("user", "u"),
		item("tool", "tool-A"),
		item("assistant", "a"),
		item("tool", "tool-B"), // 6 bytes
		item("error", "e"),
	)
	cmd := m.handleCopyLastCommand("tool")
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	assertLastSystemContains(t, m, "tool")
	assertLastSystemContains(t, m, "6 bytes")
}

func TestCopyLast_FilterError(t *testing.T) {
	m := newTestModelWithMessages(
		item("user", "u"),
		item("assistant", "a"),
		item("error", "critical-error-payload"), // 22 bytes
		item("assistant", "a2"),
	)
	if cmd := m.handleCopyLastCommand("error"); cmd == nil {
		t.Fatal("expected cmd")
	}
	assertLastSystemContains(t, m, "error")
	assertLastSystemContains(t, m, "22 bytes")
}

func TestCopyLast_FilterUser_ReturnsUserMessage(t *testing.T) {
	m := newTestModelWithMessages(
		item("user", "my last question"), // 16 bytes
		item("assistant", "a"),
	)
	if cmd := m.handleCopyLastCommand("user"); cmd == nil {
		t.Fatal("expected cmd")
	}
	assertLastSystemContains(t, m, "user")
	assertLastSystemContains(t, m, "16 bytes")
}

func TestCopyLast_All_CopiesFullScrollbackJoined(t *testing.T) {
	m := newTestModelWithMessages(
		item("user", "hello"),
		item("assistant", "hi"),
		item("tool", "ran x"),
	)
	cmd := m.handleCopyLastCommand("all")
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	// System message should say "full scrollback".
	assertLastSystemContains(t, m, "full scrollback")
}

func TestCopyLast_EmptyScrollback_NoOpWithMessage(t *testing.T) {
	m := newTestModelWithMessages()
	cmd := m.handleCopyLastCommand("")
	if cmd != nil {
		t.Error("expected nil cmd for empty scrollback")
	}
	assertLastSystemContains(t, m, "No message to copy")
}

func TestCopyLast_FilterNoMatch_NoOpWithMessage(t *testing.T) {
	m := newTestModelWithMessages(item("user", "u"))
	cmd := m.handleCopyLastCommand("tool")
	if cmd != nil {
		t.Error("expected nil cmd when no match")
	}
	assertLastSystemContains(t, m, "No tool message to copy")
}

func TestCopyLast_SkipsEmptyRawItems(t *testing.T) {
	m := newTestModelWithMessages(
		item("assistant", ""),
		item("assistant", "real content"), // 12 bytes
		item("assistant", "   "),
	)
	cmd := m.handleCopyLastCommand("")
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	// Empty and whitespace-only items are skipped by handleCopyLastCommand;
	// the "real content" one should be selected (12 bytes).
	assertLastSystemContains(t, m, "assistant")
	assertLastSystemContains(t, m, "12 bytes")
}

// assertLastSystemContains checks that the most recently appended system
// message contains the given substring. handleCopyLastCommand uses
// printSystemMessage which appends a new MessageItem with role "system".
func assertLastSystemContains(t *testing.T, m *AppModel, want string) {
	t.Helper()
	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Role() == "system" {
			raw := m.messages[i].Raw()
			if !strings.Contains(raw, want) {
				t.Errorf("last system message did not contain %q; got: %q", want, raw)
			}
			return
		}
	}
	t.Errorf("no system message found; expected one containing %q", want)
}
