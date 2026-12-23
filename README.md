<p align="center">
  <img src="images/logo-min.png" alt="" width="96">
</p>

<h1 align="center">Relay</h1>

<p align="center"><strong>One terminal. Multiple models. One conversation.</strong></p>

Relay is a terminal chat for **Codex**, **Claude Code**, and **Antigravity**. Switch models mid-conversation or delegate a task to another model in the same project. Each CLI keeps your existing login, rules, skills, and MCP servers.

![Relay running Claude Code with the model, permission mode, and available commands visible](images/terminal-screenshot.png)

## Installation

Install at least one supported CLI, make sure it’s on your `PATH`, and sign in with `codex login`, `claude auth login`, or `agy login`. To delegate across providers, sign in to both. Git is optional and enables `/diff`. Running several editing tasks in parallel needs Git 2.38 or later.

### Option 1 · Go

Use Go 1.26 or later to install or update Relay.

```sh
go install github.com/nushey/relay/cmd/relay@latest
```

Add Go’s binary directory to your `PATH`. Run `go env GOBIN` to find it. If the output is empty, use the `bin` folder under `go env GOPATH` (usually `%USERPROFILE%\go\bin` on Windows or `~/go/bin` on Linux).

### Option 2 · Download a binary

Choose your platform from the [latest release](https://github.com/nushey/relay/releases/latest).

| Platform | File | Setup |
| --- | --- | --- |
| Windows x64 | `relay-windows-amd64.exe` | Rename it to `relay.exe`. Create `%LOCALAPPDATA%\Programs\relay`, move the file there, and add the folder to your user `Path`. |
| Linux x64 | `relay-linux-amd64` | From the download directory, run `install -Dm755 relay-linux-amd64 ~/.local/bin/relay`. Add `~/.local/bin` to your `PATH`. |

### Check your PATH and start Relay

1. Open a new terminal. Run `Get-Command relay` in PowerShell or `command -v relay` on Linux. The result should point to the binary you installed.
2. Run `relay` in your project directory. Without a saved default, Relay tries Codex, then Claude Code, then Antigravity.
3. Type `/models` to see what’s available. Press `F2` to switch models.

If you’re using Codex and signed in to Claude Code, try delegating a review.

> Ask Claude Code to review my uncommitted changes for bugs. Report what it finds without editing any files.

Press `F3` to follow the review. The result comes back to the same conversation.

## Parallel delegation

Ask for several tasks at once and the active model can delegate up to 8 of them in one turn. Relay runs up to 4 together.

- **Read tasks**, such as reviews and research, can’t edit files. They run in your project directory.
- **A single editing task** also runs in your project directory.
- **Several editing tasks, or editing and read tasks together,** give each editor its own temporary Git worktree, starting from your current files, including uncommitted ones. Relay merges the results back as unstaged changes. Outside Git, or with Git older than 2.38, an editing task must run alone.

If a task’s changes conflict with another task or with your own edits, or touch a submodule or nested repository, Relay leaves them out and keeps that worktree. `F3` shows its path. Ask the model to resolve it, then run `/clean`. `/clean` removes the worktrees kept by the current conversation and orphaned ones that no saved conversation refers to; it never removes another conversation’s worktrees. `/new` and `/clear` also remove the worktrees of the current conversation.

### Prepare worktrees

A new worktree has only tracked and non-ignored files. Two optional files in the repository root add the rest.

`.worktreeinclude` lists ignored files to copy, using `.gitignore` syntax:

```gitignore
.env
config/*.local.json
```

`.relay/worktree.json` shares ignored directories and runs a setup command:

```json
{
  "shared_dirs": ["node_modules", ".venv"],
  "setup": "pnpm install --offline"
}
```

`shared_dirs` are linked, not copied, so use them only for dependencies that tasks don’t modify. `setup` runs in each new worktree and times out after 10 minutes. Relay asks before running it in `ask` and `auto`, and asks again if the file changes. Only `yolo` runs it without asking.

## Commands

Use a name from `/models` wherever you see `CLI/model`. To start with a specific model, run `relay CLI/model` in your terminal. Inside Relay, type `/` to browse commands.

| Command | Purpose |
| --- | --- |
| `/models` | List available models by CLI. |
| `/model [CLI/model]` | Pick a model or switch directly by name. |
| `/default [CLI/model]` | Set the startup model for all projects. Use `/default -` to clear it. |
| `/new`, `/clear` | Start a fresh conversation on the current model. |
| `/resume` | Reopen a saved conversation for this directory. |
| `/mode [mode]` | Show the current mode or set it to `ask`, `auto`, or `yolo`. |
| `/skill [filter]` | Find a skill from the active CLI and insert it into your prompt. |
| `/jobs` | Check the status and results of delegated tasks. |
| `/diff [id]` | Show Git changes for the project or a specific job. |
| `/usage` | Check provider limits and reset times. |
| `/retry [[job-id] CLI/model]` | Continue a task paused by a usage limit. |
| `/clean` | Remove this conversation’s preserved worktrees and orphaned ones. |
| `/help` | List the commands available in your installed version. |
| `/exit` | Quit Relay. |

## Keyboard shortcuts

| Shortcut | Action |
| --- | --- |
| `Enter` | Send a message or confirm a selection. |
| `Shift+Enter` or `Ctrl+J` | Insert a line break. |
| `F2` | Open the model picker. Type to filter. |
| `F3` | Open, cycle through, or close delegated task details. |
| `Shift+Tab` | Cycle through permission modes. |
| `↑` / `↓` | Navigate a list, move between draft lines, or recall sent prompts from the first or last line. In job details, approvals, and questions, scroll. |
| `Ctrl+←` / `Ctrl+→` | Move by word. |
| `PgUp` / `PgDn` | Scroll one page at a time. |
| `Ctrl+W`, `Ctrl+Backspace`, or `Alt+Backspace` | Delete the previous word. |
| `Ctrl+Delete` | Delete the next word. |
| `Ctrl+U` | Clear the input. |
| `Esc` | Close a menu or panel, deny a prompt, or stop the running task. |
| `Ctrl+C` | Clear the input or stop the running task. Press again to quit. |
| `Shift` + drag | Select text to copy. |
| `Ctrl` + click | Open a link. Some terminals need `Ctrl+Shift`. |

## Permission modes

The first session starts in `ask`. Your selection applies to the active model and delegated tasks. A pending change in the header takes effect on the next turn.

| Mode | What happens |
| --- | --- |
| `ask` | Relay requests approval for commands and edits, with the exceptions below. |
| `auto` | Each CLI decides when to ask for approval. |
| `yolo` | Commands and edits run without approval, even outside the project. |

> On native Windows, Claude Code doesn’t sandbox Bash in `yolo`, so a read task can change files through it. Relay warns after the batch if the working tree changed.
>
> **Your choice persists across all projects and sessions.** After using `yolo`, run `/mode ask` to restore approval prompts.

In `ask`, Codex may run trusted commands without prompting and runs approved commands without a sandbox. Antigravity can edit project files without asking. Claude Code allows Relay’s read-only tools and follows your own rules for third-party MCP tools.

At an approval prompt, press `y` to allow once, `s` to allow for this session when offered, or `n` to deny. Press `Enter` to confirm. Session approval covers the exact command or **all file edits inside the project**.

## Sessions and recovery

| Situation | What to do |
| --- | --- |
| Reopen a conversation | Run `relay resume` from the same directory or use `/resume` in chat. |
| A task stopped unexpectedly | Run `git status` to check for partial changes. Cancelling a task leaves existing edits in place. |
| The active model hit a limit | Use `/retry` after the limit resets, or `/model CLI/model` to continue on another model. |
| A delegated task hit a limit | Use `/retry CLI/model` to send every paused task to another model, or `/retry <job-id> CLI/model` for one. |
| A parallel task’s changes weren’t merged | Run `/jobs` for the job ID and `/diff <job-id>` for its changes. A patch of each editing worktree’s changes is kept; `F3` shows its path. Apply it with `git apply <path>`. |
| The original CLI thread is unavailable | Use `/model` to start a new thread with the saved conversation visible. |

When you switch models or retry a delegation on another model, Relay sends the new model your first request, your last three messages with the replies to them, recent delegated work, pending items, and Git status. This can send one provider’s replies to another. Keep secrets out of chat. Relay doesn’t redact them.

Relay saves conversations, jobs, diffs, patches, and temporary worktrees outside your project in `%APPDATA%\relay` on Windows or `$XDG_CONFIG_HOME/relay` (usually `~/.config/relay`) on Linux.
