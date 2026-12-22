# Delegation and Interactive Verification

This document tracks reproducible checks for the current **lean MVP** build and preserves historical results from earlier builds separately.

## Current Lean Build Status

| Check | Windows amd64 | Linux amd64 |
| --- | --- | --- |
| `gofmt -l cmd internal` | Verified (clean) | N/A |
| `go vet ./...` | Verified | Cross-vet verified (`GOOS=linux GOARCH=amd64 CGO_ENABLED=0`) |
| `go test -count=1 ./...` | Verified (outside sandbox; see note below) | Unverified on Linux host |
| `go build ./cmd/relay` | Verified (`relay.exe`) | Cross-compile verified (`CGO_ENABLED=0`) |
| Claude Code `list_models` read-only auto-allow (live) | Unverified (unit-tested only) | Unverified |
| Direct write delegation (live subscriptions) | Unverified on lean build | Unverified |
| `sdd-implement` write delegation (live subscriptions) | Unverified on lean build | Unverified |
| Interactive TUI (colors, marks, wrapping, `F2`, `y/N`) | Unverified on lean build | Unverified |

> Cross-compilation does not verify terminal rendering, key handling, Git integration, or CLI execution on Linux. On Windows, running `go test` inside a restricted sandbox can hit `dubious ownership` errors on temporary Git repos; run tests in a normal user shell.

## Prerequisites for Live Checks

1. Build Relay from the repository root (`go build -o relay.exe ./cmd/relay` on Windows or `go build -o relay ./cmd/relay` on Linux) and note its absolute path.
2. Confirm local subscription logins with no provider API keys in the environment:
   - `codex login status`
   - `claude auth status --text`
   - `agy` authenticated session
3. Create clean temporary Git repositories, each with an initial commit containing `sample.txt` with a single line `start`.

In non-interactive stdin mode, any question or permission prompt consumes the next available line of input (EOF denies/cancels). Always use an interactive terminal to test permission prompts and TUI layout.

## 1. Quick Read Test

1. In a temporary repo, put a random token in `sample.txt` without mentioning it in your prompt.
2. Start `relay codex` (or pick Codex via `F2` / `/model`).
3. Ask: `Delegate once through Relay to <CLI/model> to read sample.txt and return its exact content. Do not read the file yourself or modify anything.`
4. Verify the returned token matches `sample.txt`, `/jobs` shows one `completed` job with an observed model matching the request, and `/diff <id>` shows no changes.
5. Exit with `/exit`, run `relay resume`, and ask the orchestrator to call `agent_result` twice for that ID without delegating again. Confirm the same result returns and `/jobs` still has one delegation.

## 2. Direct Write Delegation

1. Start Relay in the first clean temporary repo with `relay codex`.
2. Ask: `Delegate once to claude/<model> to append a line reading "direct" to sample.txt. Ask the subagent to return the last line and make no commits. Do not edit the file yourself.`
3. Verify the job transitions to `completed` with the observed model matching `<model>`, then ask the orchestrator to call `agent_result` twice for the same ID and confirm no second job is created.
4. Outside Relay, run `git diff HEAD -- sample.txt`, `git status --short`, and `git log -1 --oneline`. Expect one added line, no stray edits, and the original commit.

## 3. `sdd-implement` Write Delegation

1. In the second clean temporary repo, ensure `sdd-implement` is available to the orchestrator CLI.
2. Create `.spec/check/plan.md` with a single task that appends `delegated` to `sample.txt` (acceptance criterion: line appears exactly once).
3. Ask: `Execute task 1 of .spec/check/plan.md using sdd-implement in delegated mode via Relay on claude/<model>. Keep the current branch, make no commits, and record progress in .spec/check/history.md. Return the subagent result or blocker.`
4. Confirm delegation went through Relay (`/jobs` shows the job and observed model, not a native subagent), `.spec/check/history.md` exists, and `git diff HEAD -- sample.txt` shows exactly one appended line on the original commit.

## 4. Claude Code Orchestrator `list_models` Check

1. Start `relay claude` in a clean temporary repo.
2. Ask: `Call list_models from Relay MCP and list three available Codex models. Do not delegate or edit files.`
3. Expected: `list_models` runs without a permission prompt (auto-allowed only for the session's `relay_<rand>` server via `--allowedTools`).
4. Follow up by requesting a delegation to confirm `delegate` (as well as file edits and shell commands) **still** prompts interactively with `y/N`.

For Antigravity (`relay agy`), expect interactive `y/N` prompts even for `list_models`: ACP v1 lacks a scoped per-tool allow flag or canonical MCP server/tool identifier, and Relay intentionally does not pass `--dangerously-skip-permissions`.

## 5. Interactive TUI Check (Windows and Linux)

Run `relay` in a real terminal at both wide (≥ 80 cols) and narrow (< 56 cols) widths and verify:

- Brand marks render cleanly (`⇄ Relay` wide / empty screen; `⇄ R` narrow header).
- Palette renders dark charcoal background (`#12161A`) with electric lime accents (`#B8FF47`).
- Header shows active `harness/model`, repo name, and live status badge (`Ready`, `Working…`, `Permission`, `Select model`, `Paused: quota`).
- Message roles are visually distinct (`You`, `Orchestrator`, `Subagent`, `Diff`, `Error`, system notes) and wrap on word boundaries.
- Input composer is framed; `F2` opens the structured model picker (`↑/↓`, `Enter`, `Esc`).
- Permission bar displays `y Allow · n Deny · Enter Confirm · Esc Deny`.
- `PgUp`/`PgDn` scrolls history and `/exit` exits with code 0.

---

## Historical Prior-Build Results (Dec 21, 2026)

These observations come from earlier builds **before** the lean MVP refactor (before the `lipgloss` v2 TUI redesign and Task 6 MCP permission changes). They are retained for context only and do not verify the current build.

### Early Codex → Claude Code Write Delegations (pre-TUI, Windows)

- Both direct write and `sdd-implement` write passed locally with Codex and Claude Code subscriptions (`claude-sonnet-5-5` observed matching requested).
- The orchestrator recovered the result, `sample.txt` (`prueba.txt`) gained one line, the initial commit stayed intact, and the SDD run produced history.
- Stdio MCP integration tests verified all tools, session isolation, and repeated `agent_result` reads.

### Prior MVP Startup Check (Windows, stdin)

| CLI & version | Orchestrator | Subagent | Linux amd64 |
| --- | --- | --- | --- |
| Codex 0.179.0 | Started, 9 models, observed `gpt-6.3-astra` | Simulated | Simulated adapter |
| Claude Code 2.1.353 | Started, 19 models (model observed on turn) | Simulated | Simulated adapter |
| Antigravity 1.6.1 | Started, 8 models, observed `gemini-4-neon` | Simulated | Simulated adapter |

In WSL, unit tests without Git or authenticated CLIs passed; Git and authenticated CLI runs were unavailable in that distro.

### Prior Point 7 Live Stdin Checks (Windows)

Tested with Codex 0.179.0, Claude Code 2.1.354, and Antigravity 1.6.1 via piped stdin:

| Flow | Observed result |
| --- | --- |
| Codex → Claude Code (read) | Completed; observed `gpt-6.3-astra` → `claude-sonnet-5-5`; random token matched; distinct native session IDs. |
| Codex `relay resume` | Reloaded history, `/jobs` and `/diff` matched, two `agent_result` reads returned the same result with one job recorded. |
| Claude Code edit | Piped stdin consumed the next line as denial; Claude reported the blocker and Git stayed clean. |
| Claude Code → Antigravity | Prompted for `list_models` permission; stdin ended before approval, no delegation ran. |
| Codex → Antigravity (read) | Completed; observed `gemini-4-neon`; random token matched; Git stayed clean. |
| Antigravity → Codex | After an ACP update decoding fix, Antigravity prompted for `list_models` permission; ended without approval or delegation. |
