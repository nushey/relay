<p align="center">
  <img src="images/logo-min.png" alt="" width="96">
</p>

<h1 align="center">Relay</h1>

<p align="center"><strong>One terminal. Multiple models. One conversation.</strong></p>

Relay is a terminal chat for **Codex**, **Claude Code**, and **Antigravity**. Switch models mid-conversation or delegate tasks across providers in the same project, using each CLI’s existing login, rules, skills, and MCP servers.

![Switch models with F2, set reasoning effort, cycle permission modes, and keep conversation context](docs/demos/switch-model.gif)
*Switch between providers with `F2`, pick a reasoning effort level, and cycle permission modes without losing context.*

![Delegate an isolated implementer and a read-only reviewer in parallel, then inspect live progress with F3](docs/demos/delegate-jobs.gif)
*Delegate an implementer (isolated write) and a reviewer (read-only) in parallel across Claude Code and Antigravity, inspect live progress with `F3`, and read both results back in chat.*

![Review branch changes file by file with the built-in side-by-side /diff viewer](docs/demos/diff-viewer.gif)
*Review branch changes in the built-in `/diff` viewer with syntax highlighting, full-file toggles (`f`), and `Tab` view cycling.*

## Key features

- **Local CLIs, no API keys:** Uses your installed `codex`, `claude`, and `agy` subscriptions directly without copying configs or credentials.
- **One conversation across models:** Switch anytime with `F2` or `/model`. Relay sends a capped handoff of messages, replies, and recent delegations—keep secrets out of chat. The active model also gets a read-only `session_history` MCP tool to search the full chat and earlier `/renew` chains (`/new` and `/clear` start fresh; delegated agents do not get it).
- **Parallel delegation:** Ask the active model to delegate one or more tasks. Read-only tasks run in your project directory. Parallel editing tasks each run in a temporary Git worktree (starting from your current files, including uncommitted changes) and merge back as unstaged changes. Conflicts stay preserved for inspection (`F3`) and cleanup (`/clean`).
- **Delegation routing:** Use `/route` to pick a model and effort for `implementation`, `code-review`, `acceptance-review`, and `research` delegations, saved across all projects. A model named in your prompt overrides the route. Delegations to an unavailable target, or to a provider known to have 0% general quota left, are blocked with the reset time (when known) and available alternatives. The active model sees effort levels, cached quota, its own model, and your configured routes through `list_models`.
- **Built-in `/diff` viewer:** Review committed, staged, unstaged, and untracked changes side by side with syntax highlighting.
- **Local storage:** Conversations, settings, patches, and temporary worktrees live in `%APPDATA%\relay` (Windows), `~/Library/Application Support/relay` (macOS), or `$XDG_CONFIG_HOME/relay` / `~/.config/relay` (Linux).

## Install & start

Install at least one CLI on your `PATH` and sign in (`codex login`, `claude auth login`, or `agy login`). Git is optional (enables `/diff`); parallel editing requires Git 2.38+.

With Node.js 18+ on Windows, macOS, or Linux:

```sh
npm install -g @nushey/relay
```

See [INSTALLATION.md](INSTALLATION.md) for `go install`, manual binaries, and checksum verification.

**Start** inside your project directory:

```sh
relay               # uses saved /default, or falls back codex → claude → agy
relay CLI/model     # start on a specific model
relay resume        # reopen a saved conversation
```

Try delegating across models:

> Ask Claude Code to review my uncommitted changes for bugs without editing any files.

The active model’s progress messages appear in chat as it works. Press `F3` to follow each delegated task’s messages and tool activity.

## Commands

Type `/` inside Relay to browse commands. Use names from `/models` for `CLI/model`.

| Command | Purpose |
| --- | --- |
| `/models` | List available models by CLI. |
| `/model [CLI/model]` | Pick or switch the active model (and effort, if supported). |
| `/effort` | Pick the active model’s reasoning effort (no arguments). |
| `/default [CLI/model\|-]` | Show, set, or clear the global startup model and effort. |
| `/route [role [CLI/model [effort]\|-]]` | Show, set, or clear delegation routes by role. |
| `/mode [code\|plan]` | Pick or switch between Code and Plan work modes. |
| `/permission [ask\|auto\|yolo]` | Show or change the permission mode. |
| `/skill [filter]` | Search and insert a skill from the active CLI. |
| `/jobs` | View delegated task status and results. |
| `/base [branch\|-]` | Show, override, or reset the base branch for `/diff`. |
| `/diff` | Review branch changes file by file (plain patch when piped). |
| `/context` | Show conversation context usage. |
| `/usage` | Check provider usage limits and reset times. |
| `/mcp` | List MCP servers of the active CLI. |
| `/recover` | Open the recovery menu after a quota pause. |
| `/retry [[job-id] CLI/model]` | Retry a paused turn or delegated task. |
| `/clean` | Remove preserved and orphaned worktrees. |
| `/resume` | Reopen a saved conversation for this directory. |
| `/new`, `/clear` | Start a fresh conversation on the current model. |
| `/renew` | Start a clean chat on the current model carrying previous context. |
| `/help` | List available commands. |
| `/exit` | Quit Relay. |

You can keep typing while a turn runs. `Enter` queues a message (CLI skills such as `/review` included), and Relay sends one queued message per turn once the turn and its delegated tasks finish. If the turn is cancelled or fails, or Relay stays paused on quota, queued messages return to the composer. Most commands run right away. `/model` (or `F2`), `/effort`, and `/clean` apply when the turn ends, before queued messages. `/new`, `/clear`, `/renew`, `/exit`, and `/resume` (once you pick another session) stop the turn. `/new`, `/clear`, `/renew`, and `/resume` also start a new queue: once one of them replaces the conversation, messages queued before that command are discarded. Your unsent draft stays, and messages queued after the command return to the composer. If the conversation is not replaced, nothing is discarded.

## Shortcuts

| Shortcut | Action |
| --- | --- |
| `F2` | Open the model picker. |
| `F3` | Toggle or cycle delegated task details. |
| `F4` | Toggle the right sidebar on wide terminals. |
| `F6` | Focus the sidebar (`↑`/`↓` select, `Enter` toggle, `Esc` return). |
| `Tab` | Toggle between Code and Plan work modes. |
| `Shift+Tab` | Cycle permission modes. |
| `Shift+Enter` or `Ctrl+J` | Insert a newline. |
| `↑` / `↓` | Recall prompts, navigate lists, or scroll details and approvals. On an empty composer, `↑` first takes back the last queued message. |
| `Esc` | Close a panel, deny a prompt, or cancel the active turn. |
| `Ctrl+C` | Clear input or cancel the active turn; press again to quit. |

## Work & permission modes

Relay separates **work mode** (what the model should do) from **permission mode** (how approvals are handled):

- **Work modes (`Tab` or `/mode [code|plan]`):** Starts in `code` per session (preserved on `/resume` and `/renew`, reset on `/new`). `plan` frames turns for exploration and planning without modifying source code (while still allowing planning documents or specs and read-only research); `code` authorizes direct implementation.
- **Permission modes (`Shift+Tab` or `/permission [ask|auto|yolo]`):** Defaults to `ask` and persists across all projects and sessions for both the active model and delegated tasks.

| Permission | Behavior |
| --- | --- |
| `ask` | Prompts for approval (`y` once, `s` session when available, `n` deny). |
| `auto` | Each CLI decides when to ask for approval. |
| `yolo` | Runs commands and edits without approval, even outside the project. |

> Run `/permission ask` to restore prompts after using `yolo`. In `yolo`, read tasks can run shell commands without approval; Relay warns after the batch if the working tree changed.

## Reviewing changes (`/diff`)

`/diff` compares your working tree with the branch split point from the remote’s default branch. Override it per repository with `/base dev` (or `/base origin/dev`), or reset detection with `/base -`. Before the first commit, it shows initial files.

Select a file with the arrow keys and `Enter` to open it side by side (old left, new right):

| Key | Action |
| --- | --- |
| `f` | Toggle between changed sections and complete files. |
| `Tab` | Cycle side by side → new file → old file. |
| `↑` / `↓` | Scroll (both columns together in side-by-side view). |
| `←` / `→` | Collapse/expand folders in the tree, or pan long lines in a file. |
| `Esc` | Return to the tree, then to chat. |

## Reasoning effort

Models that support reasoning effort prompt for a level after `/model`, `F2`, and `/default` (`Esc` cancels), or anytime via `/effort`. The active effort appears beside the model in the header. For delegated tasks, mention the desired effort in your prompt or set it per role with `/route`.

## Context, quota & recovery

On wide terminals, the right sidebar (`F4` toggle, `F6` focus) shows workspace, context usage, active-provider remaining quota, uncommitted changes, and configured routes, while the composer border pairs work and permission modes (`Code | ask`). When the sidebar is hidden, the footer surfaces compact amber warnings only when limits are approached. Warnings never switch or renew on their own:

- **Context:** suggests `/renew` at 400,000 tokens or 80% of the model’s window.
- **Quota:** Relay checks quota at startup and after each turn for every CLI used in that turn. Turns that finish during a check share one follow-up check for that CLI. Relay suggests `/model` at 10% or less left. Automatic checks fail silently. Run `/usage` to inspect errors.

When a quota limit pauses a turn or delegation, Relay opens a recovery menu (press `Esc` to stay paused, `/recover` to reopen). It keeps the pause across restarts and never retries automatically or undoes file edits.

| Paused | Command | Result |
| --- | --- | --- |
| Active turn | `/retry` | Resends the pending request on the same thread. |
| Active turn | `/model CLI/model` | Continues on a new thread with a handoff and recorded activity. |
| Delegated tasks | `/retry CLI/model` | Fresh attempt for each paused job with its own recorded activity. |
| One delegated task | `/retry job-id CLI/model` | Fresh attempt for that job only. |

**Privacy & limits:** Recovery covers quota pauses (not general crashes). Handoffs and retries send chat messages, task summaries, and limited activity metadata (action kind, start/finish, and project-relative paths—raw commands, URLs, search queries, and tool titles are omitted). A *finished* action only means the tool call ended, not that it succeeded. A paused editing task has not merged its edits; check any saved patch or preserved worktree via `F3`.

## Worktree setup (optional)

Parallel editing worktrees include tracked and non-ignored files. Add either file at the repo root to bring in ignored assets or dependencies:

- **`.worktreeinclude`** — ignored files to copy (`.gitignore` syntax):
  ```gitignore
  .env
  config/*.local.json
  ```
- **`.relay/worktree.json`** — read-only dependency folders to link and a setup command to run in each new worktree:
  ```json
  {
    "shared_dirs": ["node_modules", ".venv"],
    "setup": "pnpm install --offline"
  }
  ```
