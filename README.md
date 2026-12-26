<p align="center">
  <img src="images/logo-min.png" alt="" width="96">
</p>

<h1 align="center">Relay</h1>

<p align="center"><strong>One terminal. Multiple models. One conversation.</strong></p>

Relay is a terminal chat for **Codex**, **Claude Code**, and **Antigravity**. Switch models mid-conversation or delegate tasks across providers in the same project, using each CLI’s existing login, rules, skills, and MCP servers.

![Relay running Claude Code with the model, permission mode, and available commands visible](images/terminal-screenshot.png)

## How it works

- **Native local CLIs:** Relay talks directly to your installed `codex`, `claude`, and `agy` CLIs using your local subscriptions—no API keys or copied config.
- **One conversation across models:** Switch the active model anytime with `F2` or `/model`. When you switch providers or retry a paused task on another model, Relay sends your messages, model replies, recent delegations, and Git status to the new provider, up to a size limit—keep secrets out of chat.
- **Single and parallel delegation:** Ask the active model to delegate one or more tasks. Read-only tasks run directly in your project directory. Parallel editing tasks each run in a temporary Git worktree starting from your current files (including uncommitted changes) and merge back as unstaged changes. Conflicting worktrees are kept so you can inspect them (`F3`) and clean them up with `/clean`.
- **Local storage:** Conversations, base branch settings, patches, and temporary worktrees are stored outside your project in `%APPDATA%\relay` (Windows) or `$XDG_CONFIG_HOME/relay` / `~/.config/relay` (Linux).

## Installation

Install at least one supported CLI on your `PATH` and sign in (`codex login`, `claude auth login`, or `agy login`). Git is optional (enables `/diff`); parallel editing tasks require Git 2.38 or later.

### With Go (1.26+)

```sh
go install github.com/nushey/relay/cmd/relay@latest
```

Ensure Go’s `bin` directory (`go env GOBIN`, or `$(go env GOPATH)/bin`) is on your `PATH`.

### Prebuilt binary

Download the binary for your platform from the [latest release](https://github.com/nushey/relay/releases/latest):

| Platform | File | Setup |
| --- | --- | --- |
| Windows x64 | `relay-windows-amd64.exe` | Rename to `relay.exe`, place in a folder such as `%LOCALAPPDATA%\Programs\relay`, and add it to your `Path`. |
| Linux x64 | `relay-linux-amd64` | Run `install -Dm755 relay-linux-amd64 ~/.local/bin/relay` and ensure `~/.local/bin` is on your `PATH`. |

### Start Relay

Run `relay` inside your project directory (or `relay CLI/model` to pick a model, or `relay resume` to reopen a saved conversation). Without a saved `/default`, Relay tries Codex, then Claude Code, then Antigravity.

Try delegating across models:

> Ask Claude Code to review my uncommitted changes for bugs without editing any files.

Press `F3` to follow delegated tasks; results return to the same conversation.

## Usage

### Commands

Type `/` inside Relay to browse commands. Use names from `/models` for `CLI/model`.

| Command | Purpose |
| --- | --- |
| `/models` | List available models by CLI. |
| `/model [CLI/model]` | Pick or switch the active model, then its effort level if it has any. |
| `/effort` | Pick the reasoning effort level of the active model. |
| `/default [CLI/model]` | Show or set the startup model and effort for all projects (`/default -` clears both). |
| `/mode [ask\|auto\|yolo]` | Show or change the permission mode. |
| `/skill [filter]` | Search and insert a skill from the active CLI. |
| `/jobs` | View delegated task status and results. |
| `/base [branch\|-]` | Show, set, or reset the base branch for `/diff`. |
| `/diff` | Review the current branch's changes file by file. |
| `/context` | Show how full the conversation context is. |
| `/usage` | Check provider usage limits and reset times. |
| `/retry [[job-id] CLI/model]` | Continue a conversation or delegated task paused by a limit. |
| `/clean` | Remove preserved and orphaned worktrees. |
| `/resume` | Reopen a saved conversation for this directory. |
| `/new`, `/clear` | Start a fresh conversation on the current model. |
| `/renew` | Start a clean chat on the current model that receives the previous context. |
| `/help` | List available commands. |
| `/exit` | Quit Relay. |

### Reasoning effort

Some models offer reasoning effort levels, which differ by CLI and model. `/effort` lists the levels of the active model; it takes no arguments. `/model`, `F2`, and `/default` also ask for a level after you choose a model that has them; `Esc` cancels the switch or the save. The status line shows the active effort next to the model. Until you choose one, the CLI uses its own default.

To set the effort of a delegated task, name it in your request:

> Ask Claude Code to review my uncommitted changes with high effort without editing any files.

### Reviewing changes

`/diff` compares the working tree with the point where your branch split from its base, so committed, staged, unstaged, and non-ignored untracked changes appear together. Commits made only on the base branch are left out.

Relay detects the base from the remote's default branch. `/base dev` or `/base origin/dev` overrides it for this repository and is remembered across sessions, `/base` shows the current base, and `/base -` restores detection. Before the first commit, `/diff` shows the initial files.

Pick a file in the tree with the arrow keys and `Enter`. It opens side by side, old on the left and new on the right.

| Key | Action |
| --- | --- |
| `f` | In the side-by-side view, switch between the changed sections and both complete files, keeping the same edit in view. |
| `Tab` | Change the view: side by side, complete new file, complete old file, then side by side again. |
| `↑` / `↓` | Scroll; side by side, both columns move together. |
| `←` / `→` | In the tree, collapse or expand a directory. In a file, scroll long lines horizontally; side by side, both columns move together. |
| `Esc` | Return from the file to the tree, then to the chat. |

When output is piped, `/diff` prints the same comparison as a plain-text patch.

### Reading the screen

- **Steps:** while a turn runs, Relay shows its last eight steps. When the answer arrives they fold into one line with the number of steps, the files edited, and the steps that failed. `Ctrl+O` opens and folds them again.
- **Status line:** the last row shows the model and effort, the repository and branch, and the permission mode. Narrow terminals drop the branch first, then the repository, then the effort.
- **Outside the screen:** the window title starts with `▲` when Relay needs you. If the terminal reports that you are in another window, Relay also sends a notification when a turn ends or needs an answer. Both depend on what your terminal supports.

### Context and quota warnings

Relay shows these figures in the status line only when they need attention. `/context` and `/usage` show them at any time, and `F2` lists the quota left next to each model once its CLI reports it (`5h 61% wk 87% left`).

- **Context:** when a turn leaves the conversation at 400,000 tokens or more, or at 80% of the model's window, Relay suggests `/renew`. If the CLI does not report the window size, only the token limit applies.
- **Quota:** Relay checks quota in the background at startup and after turns, at most every 5 minutes per CLI. When a window has 10% or less left, it suggests `/model`. Some windows apply to a single model, so check the window name.

Relay only warns; it never switches or renews on its own. A failed check is silent; `/usage` shows the error.

### Shortcuts

| Shortcut | Action |
| --- | --- |
| `F2` | Open the model picker. |
| `F3` | Toggle or cycle through delegated task details. |
| `Ctrl+O` | Show or fold the steps of every turn. |
| `Shift+Tab` | Cycle permission modes. |
| `Shift+Enter` or `Ctrl+J` | Insert a newline. |
| `↑` / `↓` | Recall prompts, or move through lists and approval choices. |
| `PgUp` / `PgDn` | Scroll the chat, or a long command waiting for approval. |
| `Esc` | Close a panel, deny a prompt, or cancel the active turn. |
| `Ctrl+C` | Clear input or cancel the active turn; press again to quit. |

### Permission modes

Sessions start in `ask`. The selected mode applies to both the active model and delegated tasks.

| Mode | Behavior |
| --- | --- |
| `ask` | Prompts for approval: allow once (`y`), allow for the session when available (`s`), or deny (`n`, the default). `Enter` confirms. |
| `auto` | Each CLI decides when to ask for approval. |
| `yolo` | Runs commands and edits without approval, even outside the project. |

> Permission mode persists across all projects and sessions—run `/mode ask` to restore prompts after using `yolo`. In `yolo`, read tasks run commands without approval (and shell commands are not guaranteed to be read-only); Relay warns after the batch if the working tree changed.

### Worktree setup (optional)

Parallel editing worktrees include tracked and non-ignored files. Add optional files at the repository root to bring in ignored assets or dependencies:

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
