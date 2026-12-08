# Security Review — fix-issue-8

Scope: panic/timeout wrappers, `/copy-last` clipboard surface, clipboard probe, and raw-content exposure. Threat model: local, trusted user; adversarial inputs reach the process via (a) LLM-produced tool arguments/results, (b) MCP server tool responses, (c) terminal environment.

## CRITICAL FINDINGS

None.

## HIGH

None with plausible exploit paths under the stated threat model.

## MEDIUM

### M1. Panic stack trace may log tool arguments / secrets
`internal/agent/tool_wrappers.go:50-58` — `recoverTool` logs `debug.Stack()` verbatim. Go stack traces include caller argument values for the top frames, so a tool whose `Run` panics after receiving an argument containing an API key, OAuth token, or user-pasted credential will have those values written to the `charmbracelet/log` sink. Under default log routing this goes to stderr / the debug log file. Two aggravators: (a) MCP tools regularly receive auth-adjacent payloads; (b) the tool `call` struct is the second argument to closures inside the wrapped `Run`, so its content (including `call.Input` JSON) may appear in the dump.

Recommendation: log `panic` value and `tool` name only, and drop the stack trace (or gate it behind a debug flag). If a stack is required for triage, scrub or truncate strings longer than N bytes. CWE-532. OWASP A09:2025.

### M2. `/copy-last all` has no size cap and no confirmation
`internal/ui/model.go:3563-3580` — iterates the entire `m.messages` slice, concatenates every `Raw()` into one `strings.Builder`, then hands it to `clipboard.CopyToClipboard`. There is no cap, no redaction, and no prompt. The scrollback is arbitrary-size: long sessions can contain hundreds of MB (file reads, full diffs, tool outputs). Two concerns:

- **Exfiltration surface** — the entire scrollback frequently contains model-echoed secrets (API keys the user pasted, file contents with passwords, env dumps from `env` bash calls). A single keystroke (`Ctrl+X y` when args happen to match, or `/copy-last all`) moves all of it to the OS clipboard plus the terminal OSC 52 channel. Clipboard managers (e.g. GPaste, Klipper, Windows clipboard history) then persist those bytes to disk.
- **DoS-ish** — `atotto/clipboard` on Linux shells out to `xclip`/`wl-copy` with the payload on stdin. A 500 MB scrollback will stall the UI event loop while the external binary consumes it; OSC 52 also serializes the whole string into the terminal I/O.

The feature is user-initiated, so this is not a privilege violation, but it is a sharp edge that warrants (a) a byte cap (e.g. 1 MB with a printed message when truncation occurs), and (b) confirmation for the `all` variant. The per-item form (`/copy-last error`, etc.) is fine — it's bounded to a single item. Align with OWASP A10 (fail safe) and agent-security "high-risk action confirmation".

### M3. Panic recovery swallows parent context cancellation semantics
`internal/agent/tool_wrappers.go:107-116` — the select returns a deadline-exceeded error response when the inner context was cancelled *by the caller* at the same instant the per-call deadline fired. The guard `!errors.Is(ctx.Err(), context.Canceled)` tries to handle this but there's still a race: if the parent cancels after `callCtx` already tripped on deadline, the code reports "timed out" even though the real cause was user Ctrl-C. This is a correctness/UX issue more than a security one, but in a defense-in-depth context, conflating cancellation with timeout can hide malicious long-running tools from log correlation. Low exploitability. Noted here because it brushes against A10 (mishandling exceptional conditions).

## LOW

### L1. Goroutine leak on tool that ignores context
`internal/agent/tool_wrappers.go:88-102` — when a tool's `Run` blocks forever ignoring `callCtx.Done()`, the select path returns to the caller on deadline, but the goroutine and the goroutine-captured `done` channel (buffered=1) survive until the inner `Run` eventually returns. For a well-behaved tool that respects context, the goroutine exits quickly. For a pathological tool (native code calling a C library that blocks on a socket with no cancel hook, for example), a goroutine accumulates per timeout event. The buffered channel ensures the final send doesn't block, so the leak is bounded to one goroutine + small allocation per stuck tool. Not reachable from adversarial input in a meaningful way, but worth tracking (CWE-400). A counter/metric would be nice.

### L2. OSC 52 payload visible to anyone sharing the terminal session
`internal/ui/clipboard/clipboard.go:16-17` — `tea.SetClipboard(text)` emits the full payload base64-encoded in an OSC 52 escape. In a `tmux`/`screen` session with logging enabled, or over `ssh` with a recording MitM, or in a terminal with scrollback-to-file, the payload is stored verbatim. This is a known, unavoidable OSC 52 property, not new to this branch — but `/copy-last all` materially increases the payload size and sensitivity vs. prior narrower copy surfaces. Document it or opt OSC 52 out for the `all` variant. OWASP A02 (misconfiguration) / A04 adjacent.

### L3. Stack trace log path uses default logger sink
`internal/agent/tool_wrappers.go:52-55` — `log.Error(...)` uses the global `charmbracelet/log` logger. If a user runs kit with a debug log destination that ends up in source control (e.g. `.llm/` or a shared drop dir), M1's data ends up persisted. Coupled with M1, not independent.

## INFORMATIONAL / DESIGN NOTES

- **I1. `exec.LookPath` usage is safe.** `internal/ui/clipboard/probe.go:38,51,62-68,111-114` calls `LookPath` with compile-time string literals (`"pbcopy"`, `"wl-copy"`, `"xclip"`, `"xsel"`). No user, LLM, or env input flows into the name. No `exec.Command` is issued from probe. Lookup honors `$PATH`, so a user with a hostile `$PATH` could be redirected to a decoy binary — but that's their own shell state and not a cross-boundary issue. Acceptable.
- **I2. Env var reads are safe.** `probe.go` reads `WAYLAND_DISPLAY`, `DISPLAY`, `TMUX` only to test non-emptiness. Values are never logged, never returned via `ProbeResult`, never sent over any wire. The `tmux := os.Getenv("TMUX")` at line 84 binds the value but only the truthiness is used. No leak.
- **I3. `testfakes/` is test-only.** Verified: only `_test.go` files import `github.com/mark3labs/kit/internal/agent/testfakes`. Go's build system enforces this — a non-test file importing a `_test.go`-only package would still compile, but `testfakes` itself is a regular package, so the better guard is that no production file references it. `grep -rn testfakes` confirms: sole non-test consumers are docs. `ModeHugeOutput` / `ModePanic` cannot be reached from a shipped binary. 
- **I4. Wrapper ordering is defensible.** `wrapToolsForRobustness` applies `recoverTool(timeoutTool(...))`, so the outer recover catches panics from the inner timeout-goroutine path. The inner wrapper also has its own recover as a defense-in-depth backstop (lines 89-99). Good layering.
- **I5. `Raw()` returning raw content is by design.** It feeds the clipboard path and session export. The implementations (`message_items.go:59,155,260,389`) do not strip ANSI deliberately — downstream chooses. This is the correct contract; the risk concentration is at the *consumer* (`/copy-last all`, see M2), not the producer.
- **I6. Timeout default (5 min) is reasonable.** Long enough for legitimate tools, short enough to bound a hung tool's resource footprint. A much longer value would regress M3/L1.

## SUMMARY

No critical or high-severity issues. Implementation is defensively structured: panic recovery is correct, timeout has a buffered channel and goroutine recover, and production code cannot reach the `MisbehavingTool` fixtures. Command injection is not possible (no `exec.Command`; `LookPath` takes literals). Env var reads are cautious.

Main items to address before merge:

1. **M1** — drop or scrub the panic stack trace to prevent tool arguments leaking into logs.
2. **M2** — add a byte cap and a confirmation step (or at least a loud notice) to `/copy-last all`; typical scrollbacks contain secrets.

The remaining findings are low-exploitability or require unlikely adversary placement. OSC 52 concerns are inherent, not introduced by this branch, but newly matter because the copy payload grew.
