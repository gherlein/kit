package clipboard

import (
	"runtime"
	"strings"
	"testing"
)

// Probe is environment-dependent; these tests confirm the contract
// rather than the specific result. The one thing we can always assert
// is: Probe never panics, always returns a result, and every ProbeResult
// whose OK=false produces a non-empty Warning.

func TestProbe_AlwaysReturns(t *testing.T) {
	r := Probe()
	// Tool is only set when OK=true.
	if r.OK && r.Tool == "" && runtime.GOOS != "windows" {
		t.Errorf("OK=true but Tool empty on %s", runtime.GOOS)
	}
	// Notes must be populated so the user has something to read when
	// OK=false, and context when OK=true.
	if len(r.Notes) == 0 {
		t.Error("expected at least one note from Probe()")
	}
}

func TestProbeResult_Warning(t *testing.T) {
	// Synthesise a failed probe.
	r := ProbeResult{OK: false, Notes: []string{"no tool", "no display"}}
	w := r.Warning()
	if !strings.Contains(w, "no tool") {
		t.Errorf("Warning should include notes; got %q", w)
	}
	if !strings.Contains(w, "OSC 52") {
		t.Errorf("Warning should mention OSC 52 fallback; got %q", w)
	}
	ok := ProbeResult{OK: true}
	if ok.Warning() != "" {
		t.Error("OK probe should have empty warning")
	}
}

func TestProbeResult_Warning_EmptyNotes(t *testing.T) {
	r := ProbeResult{OK: false}
	if r.Warning() == "" {
		t.Error("failed probe should still emit a warning even without notes")
	}
}
