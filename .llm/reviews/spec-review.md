# Spec Compliance Review — branch `fix-issue-8`

Reviewed against `fix-issue8.md` (5 UI fixes) and `agent-testing-plan.md`
(robustness plan: failure matrix, fixtures, prod code changes, fuzzing).
Reviewer: rigorous compliance, no generosity for deferrals.

---

## 1. `fix-issue8.md` §2 — the five fixes

| # | Item | Status | Evidence |
|---|------|--------|----------|
| (1) | `/copy-last` slash command + keybind, roles `""/assistant/tool/error/user/all`, visible confirmation, optional leader chord `Ctrl+X y` | DONE | `internal/ui/commands/commands.go:56-73`; `internal/ui/model.go:3560-3613`, `:1457-1462`, `:3027-3028`; `internal/ui/copy_last_test.go` (8 cases); `internal/ui/scrolllist.go:14-35`; `internal/ui/message_items.go:55-61,150-157,254-270,384-391`. `Role()`/`Raw()` implemented on every concrete item. |
| (2) | Preserve selection on MouseRelease; no auto-copy; explicit copy keys `ctrl+shift+c` / `y`; `Esc` cancels; only printable keys clear selection | DONE | `internal/ui/model.go:1256-1258` (release no longer copies), `:1265-1283` (copy keys, Esc, printable-only clear). Matches spec almost verbatim. |
| (3) | (A) Document Shift+drag in the input hint; (B) wire mouse into `InputComponent` | PARTIAL | (A) done at `internal/ui/model.go:872`; (B) explicitly deferred per `.llm/reviews/deferred.md:9-22`. Spec says "Do (A) first … Do (B) only if users still complain" — acceptable per spec text. |
| (4) | Clipboard-health probe at startup; propagate atotto error via `ClipboardResultMsg`; optional `$TMPDIR/kit-clipboard.txt` fallback | PARTIAL | Probe implemented (`internal/ui/clipboard/probe.go`, `cmd/root.go:1943-1945`). Atotto error propagation and tmp-file fallback NOT implemented. `CopyToClipboard` still silently swallows atotto errors — so when `/copy-last` runs and the clipboard path is dead, the user still sees nothing. Spec directly requires this: `fix-issue8.md:389-398`. |
| (5) | Optional inline (non-alt-screen) mode | NOT DONE | Deferred by design (spec itself calls it an architectural bet held for last). Acceptable. |

---

## 2. `agent-testing-plan.md` §2 — failure-mode matrix

### Category A — Tool resolution (5 rows)

| ID | Status | Notes |
|----|--------|-------|
| A1 unknown tool | MISSING | No kit-side end-to-end test. Deferral in `deferred.md:59-61`. |
| A2 disabled via extension | MISSING | No test. |
| A3 schema validation | MISSING | No test. |
| A4 invalid JSON args | MISSING | No test. |
| A5 malformed tool_use | MISSING | No test. |

Category A: 0/5 rows covered.

### Category B — Tool execution (8 rows)

| ID | Status | Notes |
|----|--------|-------|
| B1 tool returns error | DONE | `failure_execution_test.go:77-94`. |
| B2 IsError propagates | DONE | `failure_execution_test.go:96-110`. |
| B3 tool panics → recovered | DONE | `failure_execution_test.go:33-56` + `tool_wrappers_test.go:30-50`. Process-survival is inherent to panic recovery design; wrapper at `tool_wrappers.go:44-64`. |
| B4 timeout with partial-output capture | PARTIAL | Timeout path tested (`failure_execution_test.go:58-75`); partial-output capture is NOT asserted. Spec (`agent-testing-plan.md:372-374`) requires `resp.Content` to contain the partial "chunk-1" text — the `timeoutTool` wrapper discards whatever the goroutine produced before the deadline fires. |
| B5 watchdog / hard-kill | MISSING | `deferred.md:67-71` admits goroutine leak; spec §7-5 requires quarantine; not implemented. |
| B6 huge output truncated with pointer | NOT DONE | `TestLoop_ToolHugeOutput_NotRejected` asserts the wrapper does NOT truncate — exactly the opposite of what the spec (`agent-testing-plan.md:114`, `:377-378`) calls for (truncation with marker + pointer). |
| B7 invalid UTF-8 sanitised | MISSING | No sanitisation path and no test asserting `Raw()` returns replacement chars. Fixture mode exists (`ModeInvalidUTF8`) but is unused in any loop test. |
| B8 ANSI escapes rendered safely | MISSING | Fixture mode `ModeANSIFlood` exists but no assertion that render doesn't leak, nor that `Raw()` preserves bytes. |

Category B: 3/8 fully, 1/8 partial, 4/8 missing.

### Category C — MCP transport (7 rows)

| ID | Status |
|----|--------|
| C1–C6 | MISSING — `FlakyMCPServer` fixture not built; no tests. |
| C7 | Pre-existing coverage (`deferred.md:128` / `tools/mcp_test.go`). |

Category C: 0/6 new rows covered.

### Category D — Loop orchestration (6 rows)

| ID | Status |
|----|--------|
| D1 infinite failing tool → max-steps | MISSING | Fantasy's `MaxSteps` is wired (`agent.go:418-421`) but no adversarial-loop assertion exists. |
| D2 ping-pong | MISSING | Same. |
| D3 cancel mid-tool partial preserved | PARTIAL | `TestLoop_ParentCancelDuringTool_Propagates` asserts `context.Canceled` propagates, but spec asks for partial-output capture (`agent-testing-plan.md:136`). Not asserted. |
| D4 context-overflow compaction | MISSING | Pre-step context check not implemented; deferred. |
| D5 length stop mid-tool | NOT DONE here (pre-existing `TestHandleTurnEnd_LengthEmitsWarning` is partial per spec `:138-140`; extension deferred). |
| D6 provider network error mid-stream | MISSING. |

Category D: 0/6 rows fully covered.

### Category E — Observability / UX (6 rows)

| ID | Status |
|----|--------|
| E1 tool error renders non-empty | MISSING as a dedicated test. `printToolResult` (`model.go:2956-2971`) preserves raw + role; no test asserts renderer output. |
| E2 Raw preserved on MessageItem | DONE | `scrolllist_role_raw_test.go` + `copy_last_test.go`. |
| E3 error round-trips via `/export` | MISSING. |
| E4 long error fully present in Raw | MISSING. |
| E5 panic logged with stack in `/tmp/kit/kit.log` | PARTIAL | `recoverTool` calls `log.Error` with `"stack"` field but no test asserts on the log file. |
| E6 `/copy-last` with no clipboard tool surfaces failure | PARTIAL | Probe warning is printed at startup; but `/copy-last` itself still swallows atotto errors. Spec (`agent-testing-plan.md:150-151`, and `fix-issue8.md` fix (4)) requires an *in-band* visible failure at invocation time. Not done. |

Category E: 1/6 fully, 2/6 partial, 3/6 missing.

### Category F — Session / persistence (3 rows)

| ID | Status |
|----|--------|
| F1 session write fails | MISSING. |
| F2 malformed JSONL import | MISSING. |
| F3 resume references missing tool | MISSING. |

Category F: 0/3.

---

## 3. §4 Fixtures

| Fixture | Status |
|---------|--------|
| `FakeLLM` (§4.1) | MISSING. Deferred. Without it, every Category A, D, and most E end-to-end tests are blocked. |
| `MisbehavingTool` (§4.2) | DONE, with extra `ModeIsError` and `ModeSucceedAfter` beyond the spec's list, plus 9 meta-tests (`testfakes/misbehaving_tool.go`, `_test.go`). |
| `FlakyMCPServer` (§4.3) | MISSING. |
| `ScrollbackHarness` (§4.4) | MISSING. |
| Golden-file dir `internal/agent/testdata/` (§4.5) | MISSING. |

---

## 4. §7 Production code changes

| # | Change | Status |
|---|--------|--------|
| 1 | Panic-recovery wrapper | DONE (`tool_wrappers.go:44-64`, applied in `agent.go:251-253, 385-387`). |
| 2 | Per-turn max-steps cap | NOT DONE as specified. Spec asks for `Config.MaxStepsPerTurn` (default 50) emitting `FinishReasonMaxSteps`. Kit reuses fantasy's existing `MaxSteps` (`agent.go:418-421`); no new field, no default of 50, no explicit `FinishReasonMaxSteps` emission, no test. |
| 3 | Soft pre-step context-budget check | MISSING. |
| 4 | Per-tool timeout with partial-output capture | PARTIAL. Timeout wrapper exists; partial-output capture does not — a streaming tool's accumulated output is discarded at deadline (`tool_wrappers.go:78-118` returns only the generic "timed out" string). |
| 5 | Watchdog / quarantine for tools that ignore ctx | NOT DONE. No quarantine list; goroutine leak acknowledged in `deferred.md:67-71`. |
| 6 | `MessageItem.Raw()` / `Role()` | DONE. |

---

## 5. §6 Fuzz + property tests

All MISSING: no `FuzzToolResultToLLMInput`, no loop property test, no schema-fuzz test.

---

## 6. Findings by severity

### CRITICAL
- **F-C1** Fix (4) incomplete: atotto error still swallowed (`clipboard.go` unchanged for error propagation). Spec `fix-issue8.md:389-398` requires a `ClipboardResultMsg{Err error}`. User still gets silent failure on `/copy-last` — the exact regression issue #8 was filed for. `internal/ui/clipboard/probe.go` only helps at startup; runtime failures remain invisible. Maps to E6.

### HIGH
- **F-H1** B6 contradicts the spec: `TestLoop_ToolHugeOutput_NotRejected` asserts wrapper does NOT truncate. Spec `agent-testing-plan.md:114`, `:377-378` explicitly requires truncation with marker + pointer. Test is inverting the requirement.
- **F-H2** §7 change (2) not implemented. Kit relies on fantasy's `MaxSteps` with no default, no `MaxStepsPerTurn`, no `FinishReasonMaxSteps` emission, no test for D1/D2.
- **F-H3** B4 partial-output capture unimplemented (`tool_wrappers.go:107-115`). Spec `agent-testing-plan.md:371-374` explicitly cites "chunk-1" retention.
- **F-H4** Missing fixtures: `FakeLLM`, `FlakyMCPServer`, `ScrollbackHarness`, `testdata/`. Spec §9 execution order puts fixtures first; without them 4 of 6 categories cannot be exercised.
- **F-H5** Category A: 0/5 rows covered. Spec §9 step 4 requires Category A before proceeding to C/D.

### MEDIUM
- **F-M1** B5 watchdog/quarantine unimplemented (`deferred.md:67-71`). Goroutine leaks acknowledged.
- **F-M2** §7 change (3) pre-step context check unimplemented.
- **F-M3** B7, B8 modes exist on `MisbehavingTool` but no sanitisation path in the loop and no assertions.
- **F-M4** E1/E3/E4/E5 missing. Panic log-file assertion absent.
- **F-M5** D3 partial test exists but does not satisfy "partial preserved" requirement.
- **F-M6** §6 fuzzing 100% absent.
- **F-M7** Category F (all 3 rows) untouched.

### LOW
- **F-L1** Fix (3) Option B deferred; acceptable per spec but worth tracking.
- **F-L2** `timeoutTool` returns inner unchanged for `timeout<=0`; integration test at `agent_wrappers_integration_test.go:76-91` is shallow — only checks the flag is settable, not that wrappers are actually skipped downstream.
- **F-L3** `/copy-last` help / `/help` output update not verified; spec `fix-issue8.md:234-235` calls for it.

---

## 7. Summary verdict

**Substantively incomplete relative to both specs.**

`fix-issue8.md`: fixes (1) and (2) are done well. Fix (3A) done. Fix (4) is only half-done — the probe ships but the runtime error-propagation path that makes `/copy-last` failures visible is missing, which is the whole point of fix (4). Fix (5) correctly deferred.

`agent-testing-plan.md`: only Category B is meaningfully exercised (and B4/B6 diverge from spec). Categories A, C, D, E, F are essentially untouched for kit-side loop coverage. Three of four core fixtures (FakeLLM, FlakyMCPServer, ScrollbackHarness) and the testdata dir are absent, which by the spec's own §9 ordering should have been step 1. §7 production changes: 2/6 done, 2/6 partial, 2/6 missing. §6 fuzzing is 0/3. The definition-of-done §10 criteria 1, 3, 4, 6 are not met; only 2 and 5 are.

Delivered work is valuable and the foundation (Role/Raw, panic recovery, /copy-last, probe) is sound. But measuring the branch against what the two specs actually require, it ships roughly 35% of the plan, with three CRITICAL/HIGH gaps that were in-scope for this branch. The deferrals are honest but numerous; several of them (F-C1, F-H1, F-H2, F-H3) should block merge.
