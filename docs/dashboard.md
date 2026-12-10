# Dashboard

## Keys

| Key                                       | Action                                                                 |
| ----------------------------------------- | ---------------------------------------------------------------------- |
| Mouse click / double-click                | Select / focus an agent, worktree, or tmux session                     |
| Mouse click in the action menu            | Run that action                                                        |
| Mouse wheel                               | Scroll the table, focused panel, or Help                               |
| `j`/`k`, arrows                           | Move in Agents/Worktrees, browse themes, or scroll a diff/help panel   |
| `g`/`Home`, `G`/`End`                     | First/last row in Agents and Worktrees; top/bottom in diff or Help     |
| `Ctrl+j` / `Ctrl+k` / `Ctrl+n` / `Ctrl+p` | Move the selection in Sessions                                         |
| `Home` / `End`                            | First/last Session row                                                 |
| `1`–`9`                                   | Open that numbered row in Agents or Worktrees                          |
| `Tab` / `Shift+Tab`                       | Next / previous tab                                                    |
| History: type, `Enter`, `Ctrl+o`          | Search, jump or resume, fork                                           |
| History: `Ctrl+f`, `Ctrl+a`, `Ctrl+g`     | Cycle the filter, switch the scope, switch the search order            |
| `Enter`                                   | Focus the selected agent/worktree or switch/create a tmux session      |
| `/`                                       | Fuzzy-filter Agents or Worktrees                                       |
| Type, except `O` / `P` / initial `?`      | Search Sessions immediately                                            |
| `Ctrl+f`                                  | Cycle Sessions through All, Live, Inactive, Configured, and Discovered |
| `Ctrl+g`                                  | Toggle Sessions between grouped and most-recently-attached order       |
| `Shift+Left` / `Shift+Right`              | Focus the left or right preview/diff panel                             |
| `Space`                                   | Open actions; press the shown key or `Enter` to run one                |
| `G` / `End` in a paused live preview      | Resume bottom-follow                                                   |
| `s`                                       | Agents: all or this tmux session; Worktrees: this repo or all repos    |
| `t`                                       | Open the theme picker                                                  |
| `Enter` in the theme picker               | Apply the selected theme                                               |
| `Esc` in the theme picker                 | Restore the previous theme and close                                   |
| Type in the theme picker                  | Filter theme names                                                     |
| `Enter` while filtering                   | Accept an Agents/Worktrees filter or open a Session                    |
| `Esc` while filtering                     | Clear and close the filter                                             |
| Agents: `o`, `d`, `p`, `m`, `f`, `r`      | Open, diff, open PR, mark a completion seen, fetch, or remove          |
| Agents and Worktrees: `n`                 | Open the next agent that asked a question or finished unseen           |
| Agents and Worktrees: `A`                 | Start an agent from a prompt: name the branch, edit it, then create    |
| Worktrees: `a`, `o`, `d`, `p`             | Add, open, diff, or open PR when available                             |
| Worktrees: `b`, `m`, `x`, `r`             | Rebase, merge, clean up, or remove; `Enter`, `s`, or `F` confirms      |
| Worktrees: `f`, `X`                       | Fetch, or remove worktrees whose pull request merged                   |
| `b` in a diff                             | Switch between uncommitted changes and the whole branch                |
| `[` / `]` in a diff                       | Jump to the previous / next file                                       |
| Sessions: `O`, `Ctrl+r`, `P`              | Open, remove (`Enter` confirms), or switch to the previous session     |
| `PgUp` / `PgDn`                           | Page diff/Help, or the Session preview                                 |
| `Ctrl+u` / `Ctrl+d`                       | Page the focused preview, diff panel, or Help                          |
| `h` / `l`, left/right                     | Pan long preview or diff lines                                         |
| `v`, or `Ctrl+t` on any tab               | Toggle the preview without saving it; on Sessions `v` types in search  |
| `+` / `-`                                 | Resize Agents/Worktrees previews; search Sessions                      |
| `?`                                       | Open Help, current tab first; enter `?` in active Sessions search      |
| `Esc`                                     | Close a view, cancel an action, clear a filter, or quit the dashboard  |
| `q`                                       | Quit Agents/Worktrees or Help; close a diff; search in Sessions        |
| `Ctrl+C`                                  | Quit from any state, including Sessions search                         |

## Dashboard behavior

### Agents

The Pi extension writes agent status records. Before displaying a record, jumpmux checks its pane with `tmux list-panes`. Pi UI prompts show as a question state until the prompt closes. Set `JUMPMUX_STATE_DIR` to change the status directory. `jumpmux setup` honors `PI_CODING_AGENT_DIR`.

`jumpmux agent list` shows live Pi agents, and `jumpmux agent open <session-id|pane-id>` focuses one. Session IDs that identify more than one pane are ambiguous; use a pane ID.

To start an agent on a new task, press `A` on the Agents or Worktrees tab and type a one-line prompt. jumpmux asks `agent.name_command` for a branch name and fills the branch input with it; edit it if needed and press `Enter`. jumpmux then creates the worktree, opens a window for it in the project's tmux session, starts the agent with the prompt, and switches to that window. `Esc` cancels while naming runs. If naming fails, the input reads `naming failed, branch:` and holds a name built from the prompt. The CLI equivalent is [`jumpmux agent new`](cli.md#start-an-agent-from-a-prompt).

Agents sort by what needs you first: open questions, then completions you have not seen, then working agents, then the rest by latest update. Each agent keeps its `#` number while it lives, so `1`–`9` opens the agent the number was shown beside even after the rows re-sort. A closed agent's number goes to the next new agent.

Press `n` on the Agents or Worktrees tab to open the next agent that asked a question or finished unseen. It skips the pane you are in and continues after it, so repeated presses visit every waiting agent. The key appears in the footer only while an agent waits.

A completion is seen when its pane is focused or explicitly marked seen from the dashboard. On an unseen completed agent, press `m` directly or choose Mark seen from `Space`. Acknowledgement clears its tmux completion marker.

To close an agent, press `r` or choose Remove agent from `Space`, then press `Enter`. jumpmux first checks that the pane still runs the same Pi session, then closes the pane. Panes split next to Pi survive, and tmux closes the window only when Pi was its last pane. The worktree and branch stay.

Agent status also appears in the tmux window list. jumpmux adds a marker to the global `window-status-format` and `window-status-current-format`, or to a window's own format when that window sets one. Reloading the tmux configuration drops the marker until the next agent update. While a completion is unseen, jumpmux also sets global focus hooks at index `987654` and removes them once every completion is seen.

`jumpmux worktree add <branch> [--detach] [--json]` adds a normal worktree. A new name creates the branch from the local default branch. An existing local branch is checked out, and a branch that exists only on a remote gets a local branch that tracks it, preferring `origin`. A branch already checked out in another worktree opens that worktree instead. A name that starts with a remote, such as `origin/feature`, is refused; type `feature` to use the remote branch. Without `--detach` or `--json`, it opens a tmux shell in a new worktree, or switches to a pane already open in an existing one. `--detach` prints its path, and `--json` returns the worktree resource with `source` set to `new`, `local`, `remote`, or `existing-worktree`.

In the dashboard, press `a` and type a branch name. As you type, the Add worktree panel shows the branch, the worktree path, and what `Enter` will do: `New branch from main`, `Uses the existing local branch`, `Tracks origin/<branch>`, or `Already checked out here`. In the last case the path is the existing worktree and `Enter` opens it. When `Enter` would fail, the panel says why instead: an invalid name, a name that starts with a remote, or a missing local default branch.

Agent rows show Project, Branch, Git, PR, Where, Status, and Title. Title is last and takes the width left over. Set [`[columns]`](configuration.md) to change the order or hide columns in Agents and Worktrees. The Title says what the agent works on: the Pi session name when one is set with `/name`, otherwise the first line of the session's first prompt, read from the Pi session file, with each URL shortened to its last path part. An agent with no prompt yet falls back to the pane title. Project shows the home directory as `~`. Branch is the Git branch of the agent's directory, dim for `main` and `master`, and empty outside Git.

The table shows only what says something. An agent that finished and whose result you saw is idle: its row is dim and its Status has no mark, so the agents that work or need you stand out. The selected row and the agent whose pane you are in are never dim. A cell with nothing to report is empty, and the Git and PR columns appear only while some agent has something to show there. Status holds a mark and how long ago the state changed, as in `⠋ 23s`, `? 2m`, or `9d` for an idle agent: a spinner for working, `?` for a question, and the unseen mark for a result you have not looked at. A working agent that has not reported for over an hour shows the `󰔛` mark, `old` in plain mode, with no spinner. Only the first minute changes every second. The preview is titled with the project and branch. The footer lists what you do to an agent; `?` shows every key, including scope, theme, and actions. The tab label and footer name the scope only when it is narrowed to this tmux session.

The Where column shows the tmux location as `session:window`, for example `scratch:4`, and adds the pane index, as in `scratch:4.2`, when two agents share a window. When the session is named after the project and the Project column is on the row, only the window shows, as in `:4`. A long session name is shortened with `…` and keeps its window. The filter matches the location, so `/@labs` and `/labs:4` work. The Title keeps at least a third of the row. When the row is too narrow for that, columns are hidden in this order: Git, PR, Branch, Project. Where is never hidden. To keep Git on a narrower terminal, leave out a column you need less, such as `branch` or `pr`, in [`[columns]`](configuration.md); a hidden column frees its width. In the Worktrees tab, the Agent column shows `+N` for extra agents and the preview lists each agent with its pane location.

The preview captures up to 200 lines from the selected pane every 500 ms while the terminal has focus. It starts with the pane location, such as `Pane dev:2.1 (editor)`, preserves SGR colors, and strips Pi's prompt and footer. Scrolling up shows `PAUSED line/total`. Press `G` or `End` to follow new output again. When focus returns, jumpmux refreshes the data and selected preview.

Working agents show a Braille spinner. Set `JUMPMUX_REDUCED_MOTION=1` to replace animation with a static loader and reduce clock updates to once per second.

### Sessions

Configure session locations and discovery commands in `$XDG_CONFIG_HOME/jumpmux/config.toml` or `~/.config/jumpmux/config.toml`. See [Configuration](configuration.md) for the schema and examples.

Press `Ctrl+f` to cycle through All, Live, Inactive, Configured, and Discovered. The filter resets when jumpmux exits.

Session icons:

- ``: live
- ``: configured and inactive
- ``: discovered
- ``: remote, not cloned yet
- Plain mode: `L`, `C`, `R`, and `+`

With `sessions.clone_root` set, a search also lists repositories of your gh account and its organizations that are not cloned yet. They show `remote, not cloned` in the path column. A session whose name contains the search sorts above them, so typing a name you have and pressing `Enter` opens it; a remote repository whose name contains the search sorts above looser matches. Forks are listed; archived repositories and names matching `sessions.exclude` are left out. On a remote row the footer reads `↵ Clone`: `Enter` asks to clone it into `<clone_root>/<host>/<owner>/<repo>`, and `Enter` again starts the clone. The footer shows `Cloning owner/repo… 0:23` with the elapsed time until the clone finishes and the session opens. `Esc` shows `Stopping the clone…` until jumpmux has removed the partial directory, then returns to the search; `Ctrl+C` does the same, then quits. If the clone fails, the first `Esc` dismisses the error and keeps the search. jumpmux reads your account with `gh api user` and its organizations with `gh org list`, lists each one's repositories with `gh repo list` in the background, and keeps them for six hours in `~/.cache/jumpmux/remote_repositories.json`, readable only by you, and retries a failed listing after five minutes while keeping the last list. Leaving an organization drops its repositories at the next listing. Use `sessions.exclude` to hide an organization's repositories, as in `'^loadsmart-recruiting/'`. While the list is being fetched, a search shows `fetching repos` in the header and `Fetching GitHub repositories…` under the results. A listing error, such as gh being logged out, shows the same way while searching, as `repos unavailable` and the reason; it never hides the search or marks Sessions stale. jumpmux saves the list after each owner, so a dashboard closed mid-fetch keeps what arrived and later lists only the owners still missing. An owner with more than 2000 unarchived repositories is cut at 2000.

Live previews capture the active pane every 500 ms, including alternate-screen programs such as `btop`. Inactive configured entries show a creation hint. When an agent is running and the terminal is at least 80 columns wide, an Agent column shows, for each live session, the status of the agent that most needs attention and `+N` for its other agents.

jumpmux merges rows with the same name, and drops a discovered directory that a configured entry already covers. Configured paths take precedence; live-only rows use the active pane path. Rows appear in three groups: live, configured, and discovered. Each group sorts by name. Press `Ctrl+g` to sort by the `Last` column until jumpmux exits. Searches sort by fuzzy match score. The `/` filter on Agents and Worktrees matches and sorts the same way.

Press `Space` for actions available on the selected row. Press the shown key from the table or menu, or select an action and press `Enter`. The Sessions `P` action switches to the previous session even when no row is selected. Opening a selected row, adding a worktree, or switching to the previous session exits the dashboard; failures leave it open. Worktree actions include add, open, diff, PR, rebase, merge, cleanup, and removal. Worktree rebase and merge use native Git against the local default branch. Merge is fast-forward-only and runs in the worktree that has the default branch checked out. It requires both worktrees to be clean, preserves commits, and keeps the worktree. In a bare repository layout, the bare directory is not listed. Existing `worktree_backend` settings are unsupported and must be removed. Removing a live session does not delete its configured entry.

Before removing a worktree, jumpmux checks tmux and reads `git status`. If a tmux pane in any session has its directory inside the worktree, or sits in a window jumpmux opened for it, the confirmation lists each pane as `session:window.pane (window-name)` and only `Esc` works. Close those panes yourself; jumpmux does not close them, because that would kill what runs in them. The CLI refuses the removal with the same list, even with `--force`. A clean worktree is removed with `Enter`, and the branch stays. If the worktree has changed or untracked files, the confirmation shows how many, and `Enter` does nothing:

- `s` saves the changes and untracked files with `git stash push --include-untracked`, then removes the worktree. The stash is shared by every worktree in the repository, so `git stash list` and `git stash pop` restore the changes anywhere.
- `F` removes the worktree with `git worktree remove --force` and deletes the changes. This cannot be undone.

Ignored files are not stashed; Git deletes them with the worktree. The confirmation counts them and names the first three, as in `Also deletes 2 ignored paths, never stashed: .env, node_modules/`. If the worktree changes after you confirm a clean removal, jumpmux stops and asks you to press `r` again. Inside the confirmation, `r` checks the worktree again, for example after you close a blocking pane. A worktree whose directory is gone has nothing to lose, so `Enter` removes its record. A locked worktree is refused; run `git worktree unlock` first.

Press `X` to remove every worktree whose pull request merged. The confirmation lists each one. A worktree with changed or untracked files, or one open in a tmux pane, is skipped and says why; jumpmux never stashes or discards in bulk. `Enter` removes the rest and keeps their branches. `D` also deletes each branch that still points at the commit that merged; a branch with later commits stays. Before each removal jumpmux reads the pull request again, from GitHub data at most a minute old. The primary, current, locked, and stale worktrees are never offered.

Press `s` on the Worktrees tab to also list the worktrees of other repositories: those where an agent runs and those of configured sessions. The tab label then reads `Worktrees N · All`, and the choice resets when jumpmux exits. Actions run in the selected row's repository, including `a` and `A`. Each repository uses its own default branch, and jumpmux calls `gh pr list` once per listed repository.

### History

The History tab lists your past Pi sessions: the closed session files under `~/.pi/agent/sessions`, newest first. Live sessions are on the Agents tab, so they are left out until `Ctrl+f` includes them. It follows `PI_CODING_AGENT_SESSION_DIR` and `PI_CODING_AGENT_DIR`. Open it with `Tab` or `jumpmux -t history`.

Each row shows ID, Title, Project, and Updated. The ID is the first eight characters of the Pi session ID, which `jumpmux history open` and `pi --session` accept, and it can be searched. Terminals narrower than 70 columns hide it. A closed session the agent never answered, not even with a tool call, is left out. With the All, Live, or Named filter, a State column is added. State is a word: `live` when a tmux pane has the session open, `ask` when that agent waits for you, `fork` for a closed session forked from another, and `-` for other closed sessions. The Title is the name set with `/name`, else the first line of the first prompt. Project shows the home directory as `~`. Sessions older than a month show a date, as in `Sep 28`, or `Sep 2023` for an earlier year. Narrow terminals hide Project.

Type to search, as in Sessions. Every word must appear in the title, the first prompt, the last reply, or the folder; case does not matter. A session whose title has all the words sorts first, then the newest. While searching, `Ctrl+g` switches to newest first. A word that starts with `@` names the project instead of searching text: `@jumpmux` lists only that project's sessions, worktrees included, and `@jumpmux rebase` searches inside it. When no project has exactly that name, `@` matches projects whose name contains it, and `@~` is the home folder. `Ctrl+f` cycles Closed, All, Live, and Named. `Ctrl+a` switches between all projects and this project, which is the folder jumpmux started in and its `__worktrees`. The footer names the filter and the scope; the tab label shows the count and adds them only when they are not the default.

The preview is titled with the project, and the branch when known. It shows the first prompt in up to two lines, the last reply in up to three lines without its bold, code, and leading list or heading marks, then one line with the tmux location of a live session, the message count, the age, `fork` for a session forked from another, and the folder. When the folder no longer exists, it says so before the path.

`Enter` on a live session jumps to its pane and never starts a second copy; jumpmux reads the live agents again first. On a closed one it opens a window in the project's tmux session, creating the session when needed, and runs the first word of `agent.command` with `--session <file>` in the session's folder. `Ctrl+o` does the same with `--fork <file>`, which continues in a new session file and leaves the original as it is. A session whose folder is gone is refused with the reason, since Pi resumes a session in its folder.

jumpmux reads the start of each file at once for the title, then reads new or changed files in full in the background for the name, the last reply, the model, and the message count. The header shows `indexing` meanwhile. A file that grew is read from where the last read stopped. The index is kept in `~/.cache/jumpmux/history.json`, readable only by you, because it holds prompts and replies. jumpmux lists them once at start, so the tab shows a count, then only while the tab is open. The count follows the filter and scope. [`history.exclude`](configuration.md) hides sessions by folder or title. jumpmux never changes a session file: rename and delete stay in Pi's `/resume`.

### Git

Worktree rows use the current repository. Agent rows read Git state from each agent's working directory. Agent Git cells compactly show loading, dirty line counts, rebase or conflict state, and upstream ahead and behind counts. Worktree Git cells also show the non-default base branch and distinguish committed from uncommitted line counts.

jumpmux reads the default branch from local Git metadata: `origin/HEAD`, then local `main`, then local `master`. Base-dependent actions fail clearly when no usable local default branch exists; jumpmux does not fetch automatically.

Press `f` on an agent or worktree row to run `git fetch` in that repository. The header shows `fetching` until it finishes. Fetch updates remote-tracking branches and the upstream ahead and behind counts. It does not move the local default branch that rebase, merge, and the branch diff compare with. Git runs without a terminal, so a fetch that needs a password or passphrase fails instead of prompting.

The diff view (`d`) opens on uncommitted changes. Press `b` to compare the working tree with the commit where the branch left the local default branch, which includes committed work, and `b` again to return. `[` and `]` jump to the previous and next file.

jumpmux loads `git_status_cache.json` before the first render, refreshes Git data in the background, and saves the cache on exit.

Background refreshes run only while the dashboard is on screen: the terminal has focus and the dashboard's tmux window is the active window of an attached session. For terminal focus tracking inside tmux, set `set -g focus-events on`. Each tab refreshes only the Git data it shows. The Worktrees tab refreshes the selected row and rows with agents every 5 seconds and every other row every 30 seconds. The Agents tab refreshes worktrees that host an agent, and the Sessions tab refreshes no Git data.

### Pull requests

Worktree PR cells show `#number state-icon check-icon`. Agent PR cells omit the open-state icon to reduce noise. Checks use `󰄴` for success, `󰅙` for failure, and a spinner while pending. Agent and worktree previews list up to three failed checks.

jumpmux calls `gh pr list` for each agent repository. It matches fork PRs against the branch's upstream repository and prefers an open PR. It loads `pr_status_cache.json` before the first render and keeps cached data when GitHub is unavailable.

### Themes and fonts

Press `t` to open the theme picker and browse these color schemes:

`default`, `emberforge`, `glacier-signal`, `obsidian-pop`, `slate-garden`, `phosphor-arcade`, `lasergrid`, `mossfire`, `night-sorbet`, `graphite-code`, `festival-circuit`, `teal-drift`, `catppuccin-latte`, `catppuccin-frappe`, `catppuccin-macchiato`, `catppuccin-mocha`

Built-in themes adapt to the terminal profile. Catppuccin themes use fixed palettes. jumpmux saves the selected theme in its configuration file.

Dashboard agent status uses `` for working, `` for an interactive question, `` for acknowledged completion, and ` ` for completion that still needs attention, with `W`, `?`, `D`, and `D U` in plain mode. Question status uses warning styling and takes precedence over working and done tmux window markers. Status cells use icons rather than completion labels. Set `nerdfont = false` to replace Nerd Font Git, PR, check, agent, and stale icons with text symbols. `JUMPMUX_PLAIN=1` overrides the setting for one launch.
