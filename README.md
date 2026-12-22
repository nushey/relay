<p align="center">
  <img src="logo.png" alt="Relay" width="300">
</p>

<p align="center">
  A minimal terminal chat for multi-model workflows across your local <strong>Codex</strong>, <strong>Claude Code</strong>, and <strong>Antigravity (<code>agy</code>)</strong> subscriptions.
</p>

Relay keeps you in one shared workspace and conversation while letting you either switch the active orchestrator directly (`/model` or `F2`) or delegate a single-turn task to another model over Relay's internal MCP server. Each CLI keeps its own authentication, rules, skills, and MCP servers, and one permission mode (`/mode`) applies to all of them—Relay never stores API keys, copies credentials, or edits permanent CLI configs.

## Prerequisites

- Go 1.26+ (to build from source)
- Git (optional; enables `/diff` and repository-wide locking)
- Authenticated local CLI subscriptions on `PATH`:
  - `codex login`
  - `claude auth login`
  - `agy login`

To delegate between providers, at least two CLIs must be logged in.

## Install and Update

No local clone required. Session history, `defaults.json`, and `mode.json` live outside the binary, so updating keeps your data intact.

### Option 1: Prebuilt binary (no Go required)

**Windows (PowerShell)**

```powershell
$dir = "$env:LOCALAPPDATA\Programs\relay"
New-Item -ItemType Directory -Force $dir | Out-Null
Invoke-WebRequest "https://github.com/nushey/relay/releases/latest/download/relay-windows-amd64.exe" -OutFile "$dir\relay.exe"
# Add $dir to your user PATH once if it isn't already there:
[Environment]::SetEnvironmentVariable("Path", "$([Environment]::GetEnvironmentVariable('Path', 'User'));$dir", "User")
```

To **update** on Windows, re-run the `Invoke-WebRequest` command (close any running `relay.exe` first). Verify optionally against `checksums.txt` from the release with `Get-FileHash "$dir\relay.exe" -Algorithm SHA256`.

**Linux**

```sh
curl -fsSL https://github.com/nushey/relay/releases/latest/download/relay-linux-amd64 -o /tmp/relay
chmod +x /tmp/relay
sudo mv /tmp/relay /usr/local/bin/relay   # or mv /tmp/relay ~/.local/bin/relay
```

To **update** on Linux, re-run the same three commands. Verify optionally with:

```sh
curl -fsSLO https://github.com/nushey/relay/releases/latest/download/checksums.txt
sha256sum -c checksums.txt --ignore-missing
```

### Option 2: `go install` (requires Go 1.26+, no clone)

Install or update on both Windows and Linux with the same command:

```sh
go install github.com/nushey/relay/cmd/relay@latest
```

Make sure `%USERPROFILE%\go\bin` (Windows) or `~/go/bin` (Linux) is on your `PATH`.

Release binaries are published automatically on `v*` tags via GitHub Actions. On Windows, `relay.exe` embeds the `logo-min.png` icon from `cmd/relay/rsrc_windows_amd64.syso`.

### Run

Open any project directory and run:

```sh
relay                # start with saved /default, or the first available CLI (codex → claude → agy)
relay CLI/model      # start with a specific orchestrator target (e.g. relay codex/gpt-6.3-astra)
relay resume         # reopen a saved session for the current project (arrow-key picker in TUI)
```

## Commands

| Command | Effect |
| --- | --- |
| `/models` | List discovered `CLI/model` targets across authenticated harnesses. |
| `/model [CLI/model]` | Switch the active orchestrator (accepts a bare model name when unambiguous). With no argument, opens the same model picker as **`F2`**; without an interactive terminal, prints the current orchestrator. |
| `/default [CLI/model\|-]` | View, set, or clear (`-`) the global startup orchestrator model saved in `defaults.json` without switching the active conversation. With no argument in TUI mode, opens a filterable picker marking the current default and offering a clear option. |
| `/new` | Start a fresh conversation on the active model, clearing transcript, live activity, job bar, and session permission grants while keeping saved sessions on disk. |
| `/clear` | Alias for `/new`. |
| `/resume` | Open the saved-session picker for the current directory (arrow-key filterable picker in TUI, numbered selection in non-TTY) and switch to the selected session, resuming its native CLI thread when available. |
| `/mode [ask\|auto\|yolo]` | Show or change the permission mode for the orchestrator and later subagents, keeping the conversation. See [Permissions](#permissions). |
| `/skill [filter]` | Open a filterable picker for skills preloaded from the active CLI at startup and insert `/<skill> ` into the draft (or list/filter skills in non-TTY mode). Prompts starting with an active `/<skill>` pass through to chat. For Antigravity (`agy`), the list includes all commands advertised in `available_commands_update` because the ACP payload does not separate built-in commands from skills. |
| `/jobs` | List delegated jobs with ID, target, state, observed model, and result/error. |
| `/diff [id]` | Show current Git status/diff plus changes during the last turn, or changes recorded for delegation `id`. |
| `/retry` | When the **orchestrator** is paused on quota, resend the pending input on the same thread (or use `/model CLI/model` to continue on a new thread). |
| `/retry CLI/model` | When a **subagent** is paused on quota, continue it on a new thread with the short handoff summary. |
| `/usage` | Query authenticated providers in parallel over CLI/protocol interfaces and show normalized short-window and weekly limits with reset times inline. |
| `/help` | Show the command summary. |
| `/exit` | Quit Relay. |

**Keys:**

- `F2`: open the model picker (type to filter, `Esc` closes it)
- `Shift+Tab`: cycle permission mode (`ask` → `auto` → `yolo` → `ask`) live when supported or pending for the next turn
- `Shift+Enter` / `Ctrl+J`: insert a newline in the prompt (`Enter` submits; multiline paste works as before)
- `Ctrl+W` / `Ctrl+Backspace`: delete the previous word
- `Ctrl+Delete`: delete the next word
- `Ctrl+U`: clear the active input
- `/`: open slash-command autocomplete at the start of the draft (`↑`/`↓` navigate, `Enter` inserts or runs if exact, `Esc` dismisses)
- `↑`/`↓` and mouse wheel: scroll the transcript (in a multiline draft, `↑`/`↓` moves across draft lines first); `PgUp`/`PgDn` scrolls by page
- `F3` / mouse click: open, cycle, or close the read-only subagent activity panel in the job bar
- `y`/`s`/`n` + `Enter`: answer permission prompts (`Esc` or empty `Enter` denies)
- `Esc`: close the active popup, picker, or job panel; when idle in chat, cancels the running turn
- `Ctrl+C`: exit Relay

Because mouse-wheel scrolling and job clicks enable cell-motion mouse tracking, hold `Shift` while dragging to select text in terminals without automatic fallback.

Cancelling stops the orchestrator or subagent and the commands it started. Files it already changed stay changed. The next message continues the same thread, and a cancelled delegation is recorded as `cancelled`.

### Interface and Live Activity

- **Header branch display:** Inside a Git repository, the header shows the current branch next to the project name (including a detached `HEAD` indicator), clips cleanly at narrow widths, and refreshes after turns. Outside a Git repository, only the directory name is shown.
- **Live orchestrator activity:** While the orchestrator runs (including in `yolo` mode), commands, file edits, and tool calls stream inline as compact running/completed entries and remain visible after the turn finishes. These entries stay in memory for the current session only and are not saved in session JSON or replayed by `relay resume`.
- **Read-only subagent activity panel:** Once a session has delegated jobs, a compact job bar appears above the composer showing each job's target and state. Press `F3` or click a job to view its live tool activity, final result, error, and denied actions while keeping the prompt composer bound to the orchestrator. Press `Esc` to return to the main transcript.

## How Delegation Works

Relay exposes a session-scoped internal MCP server over stdio (`relay mcp`) with four tools: `list_models`, `delegate`, `agent_status`, and `agent_result`.

1. Ask in chat to delegate (optionally naming a target model) or let the orchestrator choose from `list_models`.
2. Target resolution follows: explicit chat request > orchestrator choice. If an explicitly requested model is unavailable, Relay reports an error without silent substitution.
3. The orchestrator calls `delegate` and ends its turn. Relay records `baseHead`, runs the subagent as a single turn in the shared working tree, computes the diff against `baseHead` (`git status --short`, `git log --oneline <baseHead>..HEAD`, `git diff <baseHead>`), and returns the job ID and status to the orchestrator.
4. The orchestrator reads `agent_result` and reports the plain-text outcome or asks you when a decision is needed.

**Single shared writer:** Relay uses no Git worktrees. A project lock (`active.lock`) prevents two Relay sessions from writing to the same repository at the same time, and only one agent (orchestrator or subagent) runs per turn.

## Permissions

`/mode` sets one permission mode for every CLI. The header always shows it, the first run uses `ask`, and the last selected mode is restored in every project.

| Mode | Effect | Claude Code | Codex | Antigravity |
| --- | --- | --- | --- | --- |
| `ask` | Commands and file edits need your approval, even when the CLI's own configuration allows them. | `manual` plus `ask` rules for shell and edit tools | `untrusted`, no sandbox | `default` |
| `auto` | Each CLI decides what needs your approval. | `auto` | `on-request`, automatic reviewer, `workspace-write` sandbox | `auto` |
| `yolo` | Commands and file edits run without approval. | `bypassPermissions` | `never`, no sandbox | `--dangerously-skip-permissions` |

> **`yolo` lets the orchestrator and subagents run any command with your user account, inside or outside the project.** It stays active in later sessions and other projects until you select another mode.

Relay passes the mode when it starts or resumes a thread and never edits CLI configuration. If a CLI or model does not accept a mode, Relay reports it instead of using a more permissive one. Claude Code reports its mode only when a turn starts, so that error appears on the next message.

Pressing `Shift+Tab` cycles `ask` → `auto` → `yolo` → `ask` both while idle and during an active turn, persisting confirmed changes to `mode.json`:

- **Claude Code:** Switches live mid-turn via `set_permission_mode` when launched with `--allow-dangerously-skip-permissions`. Switching back to `ask` on a process started without `claudeAskRules` (i.e. started in `auto` or `yolo`) stays pending for the next turn so Relay never weakens `ask`'s rule overrides.
- **Codex:** Has no mid-turn approval/sandbox mutation RPC, so mid-turn `Shift+Tab` changes stay pending in the header (for example `ask → auto`) and apply automatically before the next turn.
- **Antigravity (`agy`):** Switches `ask` ↔ `auto` live via `session/set_mode` when the process was not launched with `--dangerously-skip-permissions`. Transitions involving `yolo` stay pending for the next turn because `yolo` is process-level.

A prompt shows who asks, the action, and the command or path:

- **Allow once** approves that request.
- **Allow for this session** approves the exact same command, or any file edit inside the project, until Relay closes. It is offered only for those requests and is not saved.
- **Deny** rejects it. Actions denied to a subagent are listed for the orchestrator as `denied_actions` in `agent_result`.

Limits in `ask`:

- **Claude Code:** Relay's read-only MCP tools run without a prompt. Third-party MCP tools follow your own Claude Code rules.
- **Codex:** Approved commands run without a sandbox, so your approval is the only barrier. Codex may run commands it considers safe, such as reads, without a prompt. `delegate` asks for approval.
- **Antigravity:** Its `default` mode edits files inside the project without a prompt. Shell commands do prompt.

## Sessions, Quota Pauses, and Handoffs

- **Persistence:** Conversations, job records, and diffs are saved outside the project in `%APPDATA%\relay` (Windows) or `$XDG_CONFIG_HOME/relay` / `~/.config/relay` (Linux). The saved startup default model and the permission mode live in `defaults.json` and `mode.json` in that same directory.
- **Resume:** `relay resume` and in-session `/resume` list saved sessions for the current directory (newest first) using an arrow-key filterable picker in TUI mode or numbered selection in non-TTY mode. If any job was saved in the `running` state, Relay marks it `interrupted` and prints a one-line non-blocking warning so you can check `git status`. An unreadable session file is skipped with a warning and left untouched.
- **Quota pauses:** If the orchestrator or a subagent hits a quota limit, Relay stops without switching providers silently and keeps the pending input/task. Resume with `/retry` (or `/model CLI/model`) for the orchestrator, or `/retry CLI/model` for a subagent.
- **Handoffs:** Switching orchestrators with `/model` or retrying a paused subagent passes a short (~25-line) plain summary of recent goals, recent delegation outcomes, and `git status --short`. Relay does **not** perform automated regex secret redaction—avoid pasting secrets or credentials into chat.

## Verification

```sh
go test ./...
go vet ./...
go build ./cmd/relay
```
