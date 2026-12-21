# Command line

## Usage

CLI resource commands use singular nouns. `--tab` takes `tree`, `sessions`, or `history`; `agents` and `worktrees` still open the Tree tab, which replaced those tabs.

```console
jumpmux                    # open the dashboard on the Tree tab, with the saved scope
jumpmux -t sessions        # open the Sessions tab (`--tab` also works)
jumpmux -t history         # open the History tab
jumpmux session list       # print sessions (`--json` for scripts)
jumpmux session open dev
jumpmux session last       # switch to the previous tmux session
jumpmux session clone loadsmart/api   # clone if needed, then open its session
jumpmux history list       # every Pi session, newest first (`--json` for scripts)
jumpmux history open 01a2569a         # jump to it if live, else resume it
jumpmux history fork 01a2569a         # continue in a new session
jumpmux agent list
jumpmux agent open <session-id|pane-id>
jumpmux agent new "fix the flaky cache test"
jumpmux agent next         # switch to the next agent that waits for you
jumpmux agent prev         # the same, backward
jumpmux status             # agent counts for the tmux status line
jumpmux worktree add feature/example --detach --json
jumpmux worktree list
jumpmux --list             # print available contexts
jumpmux setup              # install or update the Pi extension
jumpmux --version
jumpmux --help
```

Worktree `remove`, `cleanup`, `rebase`, and `merge`, plus Session `remove`, ask for confirmation. For non-interactive use, append `--yes` as the final argument.

`jumpmux session clone <owner/repo>` needs `sessions.clone_root` in the [configuration](configuration.md). It accepts any repository gh can reach, as `owner/repo` or `host/owner/repo`; a short name uses gh's host, `GH_HOST` or `github.com`. It asks GitHub for the exact host, owner, and case, clones with `gh repo clone` into `<clone_root>/<host>/<owner>/<repo>`, the layout ghq uses, then opens the repository's session. An existing clone opens without cloning again. A different directory at that path is refused and left alone. If the clone fails or you press `Ctrl+C`, jumpmux removes the directory it created. The session reuses the name discovery would give it; when that name belongs to another path, the parent folder is prefixed, as in `loadsmart-api`.

`jumpmux history open <id>` and `history fork <id>` take a Pi session ID or the start of one, as `history list` prints it. See [History](dashboard.md#history) for what resume and fork do.

`jumpmux worktree remove <id>` refuses a worktree with changed or untracked files. Add `--stash` to save them in the Git stash first, or `--force` to discard them, as in `jumpmux worktree remove <id> --stash --yes`. Even with `--force`, it refuses a worktree open in a tmux pane or used by a live Pi subagent. Ignored files, such as `.env` or `node_modules/`, are deleted in every mode and never stashed; the confirmation names them first, and with `--yes` jumpmux prints them after removal.

## Reach waiting agents from tmux

`jumpmux agent next` switches to the next agent that asked a question or finished unseen, in any tmux session. It visits questions first, skips the pane you are in, and continues after it, so repeated presses visit every waiting agent; `agent prev` walks the other way. It is the dashboard's `n` key as a command, for a tmux key binding:

```tmux
bind n run-shell "jumpmux agent next"
bind N run-shell "jumpmux agent prev"
```

When no agent waits, it shows `No agent waits for you` in the tmux status line, or prints it outside tmux.

`jumpmux status` prints how many agents ask a question, finished unseen, and work, across all tmux sessions, as `◆1 ●1 ◐2`, with Nerd icons when `glyphs = "nerd"`, or as `?1 *1 W2` with `glyphs = "ascii"` or `JUMPMUX_PLAIN=1`. A zero count is left out, and the line is empty when there is nothing to report. Add it to the status line:

```tmux
set -g status-right "#(jumpmux status) %H:%M"
set -g status-interval 5
```

tmux runs the command every `status-interval` seconds, so the counts can be that old.

## Start an agent from a prompt

```console
jumpmux agent new <prompt> [--branch <name>] [--repo <path>] [--background]
```

`agent new` turns a prompt into a running agent in four steps:

1. It runs `agent.name_command` to choose a branch name such as `fix/flaky-cache-test`. `--branch` skips this step.
2. It creates the branch and worktree from the local default branch. Unlike `worktree add`, it never reuses a branch: if the name exists locally or on a remote, it appends `-2`, `-3`, and so on. If another command takes the name in the meantime, the agent fails instead of joining that worktree.
3. It finds the project's tmux session: a live session started at the repository root, else the configured or discovered session for that root, else a session named after the repository. It creates that session at the root if it is not running.
4. It opens a window named after the branch in that session, starts `agent.command` there with the prompt, and switches to the window. Outside tmux, it attaches instead.

- `--repo` uses another repository instead of the current one.
- `--background` creates everything without switching and prints the agent's pane ID, which `jumpmux agent open` accepts.
- If the naming command fails, takes longer than 10 seconds, or returns an invalid name, jumpmux warns and uses `agent/<words-from-prompt>`.
- If the branch or worktree path already exists, jumpmux appends `-2`, `-3`, and so on to both.
- If a step fails after the worktree exists, jumpmux keeps the worktree and reports the error.

The agent window runs `jumpmux agent-exec <id>` through your tmux `default-shell` (or `$SHELL`) as an interactive shell, so your PATH and tool activations apply. When the agent exits, the pane keeps an interactive shell in the worktree. `agent-exec` reads a private launch file, deletes it, and replaces itself with the agent, so the command works in any shell. A launch ID works once and expires after an hour. Prompt files stay in `$XDG_STATE_HOME/jumpmux/prompts/` (default `~/.local/state/jumpmux/prompts/`) for 7 days.
