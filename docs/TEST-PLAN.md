# TEST-PLAN

This test plan is the execution-order version of `agent-testing-plan.md`.
The matrix, fixtures, and production changes there are authoritative.

## Phases

Each phase ends with `task test` passing. No phase advances with red tests.

### Phase F (foundation, unblock everything)

1. `MessageItem.Role()` / `Raw()` on all concrete types.
   - Tests: `internal/ui/scrolllist_role_raw_test.go`.
2. Panic recovery wrapper (`recoverTool`).
   - Tests: `internal/agent/tool_wrappers_test.go::TestRecoverTool_*`.
3. Tool timeout wrapper (`timeoutTool`).
   - Tests: `internal/agent/tool_wrappers_test.go::TestTimeoutTool_*`.
4. Fixtures: `FakeLLM`, `MisbehavingTool`.
   - Meta-tests: `internal/agent/testfakes/*_test.go`.

### Phase A (tool resolution failures)

- A1 unknown tool → `internal/agent/failure_resolution_test.go::TestLoop_UnknownToolName_*`
- A4 invalid JSON args → same file.
- A3 schema validation fail → same file.
- A2 disabled via extension, A5 malformed tool_use → deferred if SDK
  surface doesn't expose these cheaply; documented in deferred.md.

### Phase B (tool execution failures)

- B1 error return, B2 IsError passthrough, B3 panic recovered, B4
  timeout with partial output, B6 huge output, B7 invalid UTF-8, B8
  ANSI escapes.
- B5 block-forever watchdog → deferred (can't force-kill a goroutine);
  documented.

### Phase U (UX / UI fixes from fix-issue8.md)

- `/copy-last` command + keybind.
- Explicit copy keys + selection preservation.
- Clipboard health probe + error surface.
- Shift-drag hint in input.

### Phase C–F (rest of matrix)

- Category C MCP transport (C1–C6) with `FlakyMCPServer`.
- Category D loop orchestration (max-steps, cancellation, length stop).
- Category E observability (render, raw, export, panic log,
  /copy-last failure).
- Category F session persistence.

### Phase P (fuzz and property)

- `FuzzToolResultToLLMInput` over arbitrary result bytes.
- Randomised-driver property test asserting loop termination in
  `MaxSteps + 1` iterations.

## Fixture location

All fixtures live in `internal/agent/testfakes/`. Reason: co-located with
the package under test, exported for use by `internal/app`,
`internal/ui`, and `pkg/kit` tests. A single import path for all fakes.

## CI

Standard:
```
task test    # go test -race ./...
```
Must pass on every PR, in under 30 seconds of wall clock.

Integration (future):
```
go test -tags integration ./...
```
Gated behind `-tags integration` so it can spawn real subprocesses and
optionally make live LLM calls when `KIT_ENABLE_LIVE_LLM=1`.

## Definition of done

See `agent-testing-plan.md` §10. Concretely, for this branch:

- Tool panic does not crash the process — proven by a test.
- Tool timeout surfaces an error result and keeps the loop going.
- Unknown tool names surface an error result and keep the loop going.
- `/copy-last` yanks exact injected bytes.
- Clipboard probe surfaces "no working clipboard" when none is found.
- `task test` stays green.
