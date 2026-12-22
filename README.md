<p align="center">
  <img src="logo.png" alt="Relay" width="300">
</p>

<p align="center">
  A minimal terminal chat for multi-model workflows across your local <strong>Codex</strong>, <strong>Claude Code</strong>, and <strong>Antigravity (<code>agy</code>)</strong> subscriptions.
</p>

Relay keeps you in one shared workspace and conversation while letting you either switch the active orchestrator directly (`/model` or `F2`) or delegate a single-turn task to another model over Relay's internal MCP server. Each CLI keeps its own authentication, rules, skills, permissions, and MCP servers—Relay never stores API keys, copies credentials, or edits permanent CLI configs.

## Prerequisites

- Go 1.26+ (to build from source)
- Git (optional; enables `/diff` and repository-wide locking)
- Authenticated local CLI subscriptions on `PATH`:
  - `codex login`
  - `claude auth login`
  - `agy login`

To delegate between providers, at least two CLIs must be logged in.

## Build and Run

From the repository root:

**Windows (PowerShell)**

```powershell
go build -o relay.exe ./cmd/relay
.\relay.exe
```

**Linux**

```sh
go build -o relay ./cmd/relay
./relay
```

Run Relay from your target project directory (put the binary on `PATH` or invoke it by full path):

```sh
relay                # start with the first available CLI
relay CLI/model      # start with a specific orchestrator target (e.g. relay codex/gpt-6.3-astra)
relay resume         # reopen a saved session for the current project
```

## Commands

| Command | Effect |
| --- | --- |
| `/models` | List discovered `CLI/model` targets across authenticated harnesses. |
| `/model CLI/model` | Switch the active orchestrator (accepts a bare model name when unambiguous). With no argument, shows the current orchestrator. Press **`F2`** to open the interactive model picker. |
| `/default plan\|implement\|review\|* CLI/model` | Set a flat global default target for a role or fallback (`*`). Pass `-` to remove a default. With no arguments, lists configured defaults. |
| `/jobs` | List delegated jobs with ID, target, state, observed model, and result/error. |
| `/diff [id]` | Show current Git status/diff plus changes during the last turn, or changes recorded for delegation `id`. |
| `/retry` | When the **orchestrator** is paused on quota, resend the pending input on the same thread (or use `/model CLI/model` to continue on a new thread). |
| `/retry CLI/model` | When a **subagent** is paused on quota, continue it on a new thread with the short handoff summary. |
| `/help` | Show the command summary. |
| `/exit` | Quit Relay. |

**Keys:** `F2` switches the orchestrator model, `PgUp`/`PgDn` scrolls history, `y`/`n` + `Enter` answers permission prompts (`Esc` or empty `Enter` denies), and `Ctrl+C` exits.

## How Delegation Works

Relay exposes a session-scoped internal MCP server over stdio (`relay mcp`) with four tools: `list_models`, `delegate`, `agent_status`, and `agent_result`.

1. Ask in chat to delegate (optionally naming a target model) or let the orchestrator choose from `list_models` and `/default`.
2. Target resolution follows: explicit chat request > flat global `/default <role|*>` > orchestrator choice. If an explicitly requested model is unavailable, Relay reports an error without silent substitution.
3. The orchestrator calls `delegate` and ends its turn. Relay records `baseHead`, runs the subagent as a single turn in the shared working tree, computes the diff against `baseHead` (`git status --short`, `git log --oneline <baseHead>..HEAD`, `git diff <baseHead>`), and returns the job ID and status to the orchestrator.
4. The orchestrator reads `agent_result` and reports the plain-text outcome or asks you when a decision is needed.

**Single shared writer:** Relay uses no Git worktrees. A project lock (`active.lock`) prevents two Relay sessions from writing to the same repository at the same time, and only one agent (orchestrator or subagent) runs per turn.

## MCP Permission Behavior

- **Claude Code:** Read-only Relay MCP tools (`list_models`, `agent_status`, `agent_result`) are auto-allowed only for the current session's random `relay_<rand>` server via `--allowedTools`. `delegate`, file edits, shell commands, and third-party MCP servers still prompt normally.
- **Antigravity (`agy`):** ACP v1 does not expose a scoped per-tool allow flag or canonical MCP server/tool identifier in permission requests (only a global `--dangerously-skip-permissions` flag, which Relay never uses). Relay keeps interactive `y/N` approval prompts for Antigravity tool calls.
- **Codex:** Session-injected MCP tools run without per-tool stalls; file edits and shell commands still follow Codex's native approval prompts.

## Sessions, Quota Pauses, and Handoffs

- **Persistence:** Conversations, job records, and diffs are saved outside the project in `%APPDATA%\relay` (Windows) or `$XDG_CONFIG_HOME/relay` / `~/.config/relay` (Linux). Global defaults live in `defaults.json` in that same directory.
- **Resume:** `relay resume` reloads a project's session history. If any job was saved in the `running` state, Relay marks it `interrupted` and prints a one-line non-blocking warning so you can check `git status`.
- **Quota pauses:** If the orchestrator or a subagent hits a quota limit, Relay stops without switching providers silently and keeps the pending input/task. Resume with `/retry` (or `/model CLI/model`) for the orchestrator, or `/retry CLI/model` for a subagent.
- **Handoffs:** Switching orchestrators with `/model` or retrying a paused subagent passes a short (~25-line) plain summary of recent goals, recent delegation outcomes, and `git status --short`. Relay does **not** perform automated regex secret redaction—avoid pasting secrets or credentials into chat.

## Verification

```sh
go test ./...
go vet ./...
go build ./cmd/relay
```

See [docs/delegacion.md](docs/delegacion.md) for reproducible live delegation and interactive TUI verification steps, along with current Windows and Linux verification status.
