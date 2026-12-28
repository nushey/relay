# Relay

## Before editing

- If present, read `brief.md`, `design.md`, and `plan.md` under `.spec/relay/` and check the current point, dependencies, and acceptance criteria.
- Use `sdd-implement` to execute an approved plan. Respect task order and the caller's commit policy.
- Check Git status and preserve unrelated changes. Keep edits strictly scoped to the task.
- Keep all user-facing text, docs, and commit messages in English. Keep `.spec/` out of Git.
- Keep `README.md` concise and user-facing: lead with install, commands, shortcuts, and brief feature summaries; merge overlapping descriptions; omit internal layout rules and implementation details; and regenerate `docs/demos/*.gif` with `./scripts/demos.sh` when TUI flows change.
- Follow Gitflow: branch work from `dev` as `feat/*`, `fix/*`, or `refactor/*` (or `hotfix/*`). Cut releases with `scripts/release.sh <patch|minor|major>`.

## Architecture

- Maintain a single Go binary for Windows, Linux, and macOS using Bubble Tea v2 with `lipgloss` v2 for the TUI and `relay mcp` for the internal stdio MCP server.
- Keep session state, target resolution, and turn serialization in `internal/session`. Route both terminal and MCP actions through the same coordinator. Isolate CLI commands, protocols, and capabilities inside `internal/harness`.
- Keep the harness contract in `internal/harness`, which imports no Relay package. Each adapter (`claude`, `codex`, `agy`) imports only `harness` and `harness/process`, and requests approval only through `Options.Approve`. In production code, only `harness/registry` imports the adapters: open, discover, and query CLIs through it.
- Keep session flow in `internal/app` and only process startup in `cmd/relay`. App state belongs to `conversation`, `modes`, `prompter`, and `activity`: use their operations, never their fields. Take locks in the order mode transition, save, state; never nest state locks; hold only the transition and prompt locks while waiting for a CLI or the user. `conversation` may call the coordinator under its state lock, so the coordinator must never call the app under its own.
- Use authenticated local subscriptions for Claude Code, Codex, and Antigravity (`agy`). Preserve each CLI's native rules, skills, and MCP servers. Do not copy installations, store credentials, use API keys, or edit permanent CLI configs.
- Apply the global `/mode` (`ask`, `auto`, `yolo`; `ask` by default) to the orchestrator and subagents through launch flags and protocol parameters only. Report a mode that a CLI does not apply, and never fall back to a more permissive one.
- Discover models from each harness. Start plain `relay` with the saved global `/default` target when available (falling back to `codex → claude → agy`); resolve delegation targets as explicit request > orchestrator choice. Pause on quota exhaustion until the user decides how to continue.
- Allow one writer per project (including the orchestrator) in the shared working tree, guarded by `active.lock` against other `relay` processes. Within one process, delegation batches may run read-only subagents in parallel in the shared tree; parallel writers, or writers mixed with readers, must each use an isolated, ephemeral Git worktree. Track diffs against `baseHead`.

## Verification

- Test local behavior with simulated processes and temporary repositories. Reserve live subscriptions for end-to-end integration checks.
- Place unit tests beside the code, in a test file named after the production file they cover. Put flows that cross packages in `test/integration`.
- Take Git, config folder, and child-process test setup from `internal/testkit`, which imports only the standard library. Take the fake agent and the conformance suite from `internal/harness/harnesstest`; every adapter must pass that suite. Never import either package from production code.
- Wait on signals in tests; use `time.Sleep` only where no observable signal exists.
- Run targeted package tests for changes, and `go test ./...`, `go vet ./...`, and `go build ./cmd/relay` to validate the repo.
- Record Windows, Linux, and macOS results separately and explicitly note unverified integrations. Cross-compilation alone does not prove interactive terminal behavior on the target OS.
