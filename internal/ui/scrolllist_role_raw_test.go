package ui

import (
	"strings"
	"testing"
)

// TestMessageItem_RoleAndRaw verifies every concrete MessageItem exposes the
// role and raw-text contract required by /copy-last and by the session export.
// If any type drops these methods, /copy-last silently starts skipping that
// kind of message and the regression is hard to notice — hence this test.
func TestMessageItem_RoleAndRaw(t *testing.T) {
	const rawContent = "hello world\nline two"

	cases := []struct {
		name     string
		item     MessageItem
		wantRole string
		wantRaw  string
	}{
		{
			name:     "TextMessageItem/user",
			item:     NewStyledMessageItem("1", "user", rawContent, "[styled]"),
			wantRole: "user",
			wantRaw:  rawContent,
		},
		{
			name:     "TextMessageItem/assistant",
			item:     NewStyledMessageItem("2", "assistant", rawContent, "[styled]"),
			wantRole: "assistant",
			wantRaw:  rawContent,
		},
		{
			name:     "TextMessageItem/tool",
			item:     NewStyledMessageItem("3", "tool", rawContent, "[styled]"),
			wantRole: "tool",
			wantRaw:  rawContent,
		},
		{
			name:     "TextMessageItem/error",
			item:     NewStyledMessageItem("4", "error", rawContent, "[styled]"),
			wantRole: "error",
			wantRaw:  rawContent,
		},
		{
			name:     "SystemMessageItem",
			item:     NewSystemMessageItem("5", rawContent),
			wantRole: "system",
			wantRaw:  rawContent,
		},
		{
			name: "StreamingMessageItem/assistant",
			item: func() MessageItem {
				s := NewStreamingMessageItem("6", "assistant", "test-model")
				s.AppendChunk(rawContent)
				return s
			}(),
			wantRole: "assistant",
			wantRaw:  rawContent,
		},
		{
			name: "StreamingBashOutputItem",
			item: func() MessageItem {
				b := NewStreamingBashOutputItem("7", "echo hi")
				b.AppendStdout("hi")
				b.AppendStderr("warn")
				return b
			}(),
			wantRole: "tool",
			wantRaw:  "$ echo hi\nhi\n[stderr] warn",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.item.Role(); got != tc.wantRole {
				t.Errorf("Role() = %q, want %q", got, tc.wantRole)
			}
			if got := tc.item.Raw(); got != tc.wantRaw {
				t.Errorf("Raw() = %q, want %q", got, tc.wantRaw)
			}
			// Sanity: raw content must actually be distinguishable from the
			// styled render output. If they accidentally alias, /copy-last
			// would yank ANSI escapes.
			if styled := tc.item.Render(80); styled == tc.item.Raw() && strings.ContainsAny(styled, "\x1b") {
				t.Errorf("Raw() returned styled content with ANSI escapes")
			}
		})
	}
}
