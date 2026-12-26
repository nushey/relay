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

## How it works

- **Native local CLIs:** Relay talks directly to your installed `codex`, `claude`, and `agy` CLIs using your local subscriptions—no API keys or copied config.
- **One conversation across models:** Switch the active model anytime with `F2` or `/model`. When you switch providers or retry a paused task on another model, Relay sends your messages, model replies, and recent delegations to the new provider, up to a size limit, and asks it to inspect the working tree—keep secrets out of chat. After a quota pause, it also sends a [limited record of the interrupted activity](#resuming-after-a-quota-pause).
- **Session history:** The handoff has a size limit, so the active model also has a read-only `session_history` MCP tool to search and page through the conversation. A new provider can read the full messages of the active conversation and of the chats it was renewed from with `/renew`, not only the handoff. `/new` and `/clear` start without earlier chats. If a chat's renewal link is missing or cannot be followed, the tool reports the gap and shows the saved excerpt when there is one. Delegated agents do not get this tool.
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
| `/recover` | Choose how to continue after a quota pause. |
| `/retry [[job-id] CLI/model]` | Continue a conversation or delegated task paused by a limit. |
| `/clean` | Remove preserved and orphaned worktrees. |
| `/resume` | Reopen a saved conversation for this directory. |
| `/new`, `/clear` | Start a fresh conversation on the current model. |
| `/renew` | Start a clean chat on the current model that receives the previous context. |
| `/help` | List available commands. |
| `/exit` | Quit Relay. |

### Reasoning effort

Some models offer reasoning effort levels, which differ by CLI and model. `/effort` lists the levels of the active model; it takes no arguments. `/model`, `F2`, and `/default` also ask for a level after you choose a model that has them; `Esc` cancels the switch or the save. The header shows the active effort next to the model. Until you choose one, the CLI uses its own default.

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

### Context and quota warnings

The status line at the bottom shows the permission mode, the repository and branch, how full the active conversation is, and the quota left for the active CLI. The last two appear once the CLI reports them: the lowest 5-hour and weekly values (`5h 61% wk 87% left`), or only the lowest named limit (`wk 8% left`) when both do not fit or a low limit is neither of those. Narrow terminals drop the key hints first, then the branch, the repository, and these figures; the mode stays visible. If only one figure fits, a highlighted one wins, otherwise context.

- **Context:** when a turn leaves the conversation at 400,000 tokens or more, or at 80% of the model's window, Relay suggests `/renew`. If the CLI does not report the window size, only the token limit applies.
- **Quota:** Relay checks quota in the background at startup and after turns, at most every 5 minutes per CLI. When a window has 10% or less left, it suggests `/model`. Some windows apply to a single model, so check the window name.

Relay only warns; it never switches or renews on its own. A failed check is silent; `/usage` shows the error.

### Resuming after a quota pause

When a quota limit pauses a turn or a delegated task, you decide when and where to continue. Reopening the saved conversation keeps the pause.

In the terminal UI, a recovery menu opens by itself on a new or restored pause. It shows what is pending, the recorded activity and, for delegations, each job with any saved patch or preserved worktree. Press `Esc` or choose **Stay paused** to keep the pause, inspect with `/diff`, `/jobs` or `/usage`, and reopen the menu with `/recover`. In plain mode, Relay prints instructions instead, and `/recover` shows numbered choices.

For a paused turn of the active model:

| Choice | What happens |
| --- | --- |
| Continue with another model | You pick a model, and an effort level if it has any. The pending request goes to a new thread with a handoff. |
| Retry with current model | The pending request is sent again on the same thread. |
| Cancel pending turn | You return to chat. |

For paused delegated tasks, you can retry with the current or another model, or cancel. With several paused jobs, apply that to all of them or select one. Every job retry is a fresh attempt; **current models** keeps each job on its own model, and retrying jobs never changes the active model. Completed delegations do not run again. If no active model can receive a finished batch report, Relay keeps the report pending until you pick a model.

Cancelling keeps chat history, job results and existing edits. Nothing is undone. A cancelled request stays in the chat, later handoffs label it as cancelled, and it is not sent again. Cancelling the last paused job returns you to chat without a model call.

If resending the active model's pending request fails for another reason, such as a network error, Relay shows the error and keeps the request pending.

The pause shows a reset time only when the provider reports one general limit as exhausted. Otherwise, including model-specific or multiple limits, it shows **Reset unknown**; see `/usage` for details. Relay never retries by itself when a limit resets.

You can also skip the menu with these commands. Bare `/retry` resends the active model's request and never retries jobs.

| What is paused | Command | What the next agent receives |
| --- | --- | --- |
| Active model's turn | `/retry` | The pending request again, on the same thread. A handoff still waiting for delivery goes with it. |
| Active model's turn | `/model CLI/model` | A handoff with the recorded activity, then the pending request on a new thread. |
| Delegated tasks | `/retry CLI/model` | Each paused worker gets its original task and context, plus only its own recorded activity. |
| One delegated task | `/retry job-id CLI/model` | The same, for that task only. |

The handoff contains the pending request once, without removing anything from your saved chat. Earlier identical requests and partial replies stay. Task states and pause notices are updated before delivery. The handoff is limited to 24,000 characters; the pending request is added separately. Pause notices, task summaries, your first request and the latest exchange are kept first. The newest activity that fits comes before older chat, is listed oldest to newest, and omissions are marked.

**What is saved and shared.** Besides the handoff, the next agent can read the full messages of this conversation and of the chats it was renewed from with `session_history`. Relay saves the pause with the conversation on your machine, including the CLI and model of each attempt. The next agent, possibly from another provider, receives your messages, model replies, task summaries and results, and the pending request. For each recorded action it also receives the kind of action (such as read, edit or command), whether it started or finished, and project-relative file paths when the CLI reports them as separate fields. Commands, URLs, search queries and tool titles are left out of the activity record. They can still reach the next agent if they appear in messages, replies, tasks or results.

Relay keeps the activity of every attempt until the request or task is no longer paused, then removes that record and keeps the chat. The saved record can be larger than what is sent.

**Read the record with care.**

- **Finished** means the tool call ended. It does not show that it succeeded, that a test passed or that an edit was applied.
- **Started** without a finish means the outcome is unknown.
- No recorded actions or paths does not prove that nothing changed.

Recovery covers quota pauses, not general crashes. It does not restore files. A paused parallel editing task has not merged its edits; a retry can run in a different directory, so check any saved patch or preserved worktree (`F3`).

### Shortcuts

| Shortcut | Action |
| --- | --- |
| `F2` | Open the model picker. |
| `F3` | Toggle or cycle through delegated task details. |
| `Shift+Tab` | Cycle permission modes. |
| `Shift+Enter` or `Ctrl+J` | Insert a newline. |
| `↑` / `↓` | Recall prompts, navigate lists, or scroll details and approvals. |
| `Esc` | Close a panel, deny a prompt, or cancel the active turn. |
| `Ctrl+C` | Clear input or cancel the active turn; press again to quit. |

### Permission modes

Sessions start in `ask`. The selected mode applies to both the active model and delegated tasks.

| Mode | Behavior |
| --- | --- |
| `ask` | Prompts for approval (`y` once, `s` for session when available, `n` deny). |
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
