# Dashboard

The dashboard has three tabs: Tree, Sessions, and History. `jumpmux` opens Tree; `-t sessions` and `-t history` open the others. `-t agents` and `-t worktrees` still open Tree, which replaced those tabs, so existing key bindings work.

Every screen has the same frame. The header band holds the tabs and, on the right, what the tab counts. The status bar at the bottom starts with a pill that names the mode, such as `all`, `needs you`, `reply`, or `close`; then the keys of the selected row, then `␣ actions` and `? keys`. Prompts, questions, notices, and errors replace the keys there, so there is one place to look.

## Keys

Lowercase keys are verbs. An uppercase key only reverses its lowercase one, as `n` and `N`. Rare and risky actions sit behind `Space`, which names them before they run, and view options behind `v`.

| Key | Action |
| --- | --- |
| `j`/`k`, arrows | Move |
| `g`/`Home`, `G`/`End` | First / last row |
| `Enter` | Jump to the agent's pane, open a shell in the worktree, or open the session |
| `1`–`9` | Jump to the agent with that number |
| `n` / `N` | Next / previous agent that asked a question or finished unseen |
| `h`/`←`, `l`/`→` | Fold / unfold the row's project |
| `z` | Fold every project; when all are folded, unfold them |
| `f` | Cycle the filter: needs you, active, agents, all |
| `b` | Switch between list and board |
| `p` | Peek: a taller preview of the selected row |
| `/` | Filter the rows; `Esc` clears it |
| `i` | Send the agent a one-line message |
| `y` | Copy the last reply, session ID, path, or branch |
| `u` | Mark a finished agent seen |
| `d` | Diff of the row's worktree |
| `x` | Close the agent, or remove the worktree (asks first) |
| `c` / `a` | Start an agent from a prompt / add a worktree |
| `Space` | Actions of the selected row, in a card; one key runs one |
| `v` | View options: board, density, pinned preview, scope, theme, glyphs |
| `:` | Command palette: every action by name |
| `Ctrl+t` | Show or hide the preview, and save it for the tab |
| `+` / `-` | Grow / shrink the preview |
| `PgUp`/`PgDn`, `Ctrl+u`/`Ctrl+d` | Page the focused preview, diff, or Help |
| `G` / `End` in a paused preview | Follow new output again |
| `Tab` / `Shift+Tab` | Next / previous tab |
| `?` | Help, current tab first |
| `Esc` | Close a card, cancel a prompt, clear a filter or peek, or quit |
| `q`, `Ctrl+c` | Quit |

The `Space` card has four columns:

- **go:** `↵` jump, `o` worktree shell (a new window in the agent's worktree), `g` pull request, `n` next waiting, `h` past sessions (History filtered to the project).
- **agent:** `i` reply, `y` copy, `u` mark seen, `x` close agent.
- **worktree:** `d` diff, `s` sync (`git fetch`), `r` rebase onto the default branch, `m` merge into it, `e` erase a stale record, `x` remove worktree.
- **new:** `c` new agent, `a` add worktree, `v` view, `:` command.

An entry shows only when it applies. An agent outside Git, such as one in your home folder, has no `d` diff, `c` new agent, or `a` add worktree, since there is no repository to use; those keys say so. `o`, `g`, `h`, `s`, `r`, `m`, and `e` work only inside the card, so those letters stay free in the list, and the palette shows them as `␣ r`. The `v` card has `b` board, `d` comfortable rows, `o` order by activity or name, `h` column header, `p` pin preview, `s` this tmux session's agents, `r` worktrees of all repositories, `t` theme, and `g` glyph set. The palette (`:`) finds any of these by name, plus actions with no key, such as removing every merged worktree.

Sessions and History search as you type, so letters are text there. Their keys use `Ctrl`, as listed in their sections. In the diff view, `b` switches between uncommitted changes and the whole branch, `[` and `]` jump between files, and `c` and `C` comment on lines.

Mouse: a click selects a row or runs a card entry, a double click opens a row, and the wheel scrolls the list, the preview, or Help.

## Tree

Tree lists every agent and every worktree without an agent, one row each, grouped by project. The project of the directory jumpmux started in comes first, then the others by name. `v o` orders by activity instead: the project with the newest change first, and in each project the newest row first, worktrees without an agent last; the top line then says `by activity`, or the column header marks it when that is on. The project name shows on a project's first row; each later row has a guide in its place, `├─` while more rows follow and `└─` on the last (`|-` and `` `- `` in ASCII). The guide adds no rows and moves no column. When the list scrolls past a project's first row, the top line names the project again. Two repositories with the same folder name stay apart and show their parent folder, as in `team-a/api`, or their whole path when the parent names match too. Folds belong to the folder, not the label, so they survive a label change.

```
 jumpmux  Tree  Sessions  History                          ◆ 2  ● 1  ◐ 2  ○ 5
▍ 2 ◐ jumpmux    main                    propose new jumpmux features…   18s
 ❯1 ◆ .pi        main                    research how to use jev with…    3m
  8 ○ labs-sys…  feat/content-ownership  rebase this branch, resolve…  #133 ◌  45m
    · └─        fix/thing               no agent
```

The list has no header row by default; `v h` adds one that names the columns shown, in dim bold capitals. The sorted column has an arrow: `PROJECT ↑` by name, `AGE↓` by activity (`^` and `v` in ASCII). A row is, from the left: the `▍` bar on the agent whose pane you are in, the `❯` cursor, the jump digit, the state mark, the project, the branch, the title, Git, PR, and age. An agent keeps its digit while it lives; a closed agent's digit goes to the next new one.

State marks need no special font: `◆` asked a question, `●` finished and not seen yet, `◐` working (it turns; `JUMPMUX_REDUCED_MOTION=1` keeps it still), `○` idle, `✕` working without a report for over an hour, and `·` a worktree with no agent. The shape tells the states apart, and color only confirms it. The header counts each state. Rows use three tones. An active row is in the text color. An idle row is in a quieter secondary color that stays readable; the selected row and the agent you are in always use the text color. The faintest tone is left for the guides, the age, and `no agent`. A row that needs you, with a question, an unseen result, or no report for over an hour, has a bold branch, so it stands out without color. With 16 colors the secondary tone is the faint one.

The title is the Pi session name set with `/name`, else the first line of the first prompt, with each URL shortened to its last path part. Branches are cut at the start, as in `…/rulesets-without-bypass`, so the part that tells two branches apart stays. Age is how long ago the state changed.

A worktree that hosts agents shows as those agents, and their rows take the worktree's actions: `Space r` rebases it and `Space m` merges it. To remove such a worktree, close its agent with `x` first; the row then becomes a worktree row, where `x` removes it. A worktree row where a live Pi subagent works says so in place of `no agent`, as in `subagent reviewer` or `2 subagents: reviewer, worker`, and its preview lists each subagent with its age; subagents get no row, digit, or board card of their own, and `filter: worktrees with no agent` leaves such a worktree out. The worktrees are those of the repository jumpmux started in; `v r` adds those of other repositories. Agents outside the listed worktrees group by the name of their folder.

Columns leave as the terminal narrows: Git below 112 columns, PR below 72. From 52 to 71 columns the project moves into the title cell, where later rows of a project start with the guide, and below 52 the title and the guides go. Rows that do not fit end in `+N more · j scrolls`.

On a row of a project with more than one row, the status bar offers `h fold`. `h` folds the selected row's project into one row: its name, `▸ N items`, and one state mark per row, most urgent first. `Enter` on it jumps to its most urgent agent; `l` unfolds it. `z` folds every project, which makes a compact overview. It works only in the list without a filter or search, where every project shows, so it never rewrites folds it cannot see. A filter or a search shows matching rows of folded projects too.

`f` cycles the filter. The first three steps keep only agents, each wider than the last: needs you (a question or an unseen result), active (also working), and agents (every agent, in any state). To find worktrees to clean up, open `:` and pick `filter: worktrees with no agent`; it keeps only the worktrees no agent runs in, and the board, which shows agents, stays empty there; `b` returns to the list. `f` goes from it back to all. The pill names the filter, and `Esc` clears it. `b` (or `v b`) turns the list into a board of three columns, needs you, working, and idle, where `j` and `k` move in a column and `h` and `l` change column. A column taller than the screen scrolls with the cursor, and its header counts the cards above and below, as in `idle 12 ↓4`. The filter and `/` search narrow the board too. `v d` adds a second line to each agent: the start of its last reply and its context size. A `│` on that line carries the guide down to the project's next row. `v s` shows only the agents of the tmux session jumpmux runs in and saves it as `default_scope`.

The board, the density, the filter, the repository scope (`v r`), the folded projects, and the Sessions order (`Ctrl+g`) are kept between runs, in `$XDG_STATE_HOME/jumpmux/settings.json` (by default `~/.local/state/jumpmux/settings.json`) with the preview size. The session scope (`v s`) and the pinned preview are kept in `config.toml`. A peek is not kept.

### Preview

At 160 columns and wider, the preview sits beside the list. Below that, it takes only the rows the list does not use, when more than 10 are free, so it never pushes rows away. `p` opens a taller peek for the selected row, and `+`/`-` set its size. `Ctrl+t` or `v p` turns the automatic preview off or on and saves it as `[preview] tree`.

The preview is titled `project › branch`. Its first line holds the state, the pane location, the age, the context window, and the past sessions of the directory, as in `◆ asks · pi-conf:1.1 · 3m · ▰▰▱▱▱▱▱▱ 141k of 1M · ↺ 5 past · 01a2569a jumpmux rework`. The meter shows how full the model's context window is, from Pi's model catalog (`models-store.json` in the Pi agent directory). When the model is not in the catalog, only the size shows. `Space h` opens those past sessions in History.

For an agent, the preview then captures up to 200 lines from its pane every 500 ms while the terminal has focus, keeps SGR colors, and strips Pi's prompt and footer. Scrolling up shows `PAUSED line/total`; `G` or `End` follows new output again. For a worktree it shows the branch, path, diff counts, and recent commits.

### Agents

The Pi extension writes agent status records. Before displaying a record, jumpmux checks its pane with `tmux list-panes`. Pi UI prompts show as a question until the prompt closes. Set `JUMPMUX_STATE_DIR` to change the status directory. `jumpmux setup` honors `PI_CODING_AGENT_DIR`.

`jumpmux agent list` shows live Pi agents, and `jumpmux agent open <session-id|pane-id>` focuses one. Session IDs that identify more than one pane are ambiguous; use a pane ID.

To start an agent on a new task, press `c` and type a one-line prompt. jumpmux asks `agent.name_command` for a branch name and fills the branch input with it; edit it if needed and press `Enter`. jumpmux then creates the worktree in the selected row's project, opens a window for it in the project's tmux session, starts the agent with the prompt, and switches to that window. `Esc` cancels while naming runs. If naming fails, the input reads `naming failed, branch:` and holds a name built from the prompt. The CLI equivalent is [`jumpmux agent new`](cli.md#start-an-agent-from-a-prompt).

`n` opens the next agent that asked a question or finished unseen, and `N` the previous one. It skips the pane you are in and continues after it, so repeated presses visit every waiting agent.

A completion is seen when its pane is focused or marked seen with `u`. Marking it clears its tmux completion marker.

`x` on an agent asks to close it; `Enter` confirms. jumpmux first checks that the pane still runs the same Pi session, then closes the pane. Panes split next to Pi survive, and tmux closes the window only when Pi was its last pane. The worktree and branch stay.

Agent status also appears in the tmux window list. jumpmux adds a marker to the global `window-status-format` and `window-status-current-format`, or to a window's own format when that window sets one. Reloading the tmux configuration drops the marker until the next agent update. While a completion is unseen, jumpmux also sets global focus hooks at index `987654` and removes them once every completion is seen.

### Messages, copy, and review

Press `i` to send a one-line message to the agent without leaving the dashboard. jumpmux types it into the agent's Pi with `tmux send-keys` and presses `Enter`. First it checks that the pane still runs the same Pi session. It refuses an agent that shows a question, because the keys would answer the question dialog; press `Enter` to jump there instead. Pi treats the message as if you typed it in its pane, also while the agent works. That includes a draft: text you typed in Pi's editor and did not send is sent along with the message, so send or clear a draft first.

Press `y`, then a key, to copy to a tmux buffer and, with tmux 3.2 or later, the system clipboard: `y` the whole last reply, `i` the Pi session ID, `d` the path, `b` the branch. Any other key closes the menu.

In the diff view, press `c` to choose a line: `j`/`k` move the mark, the status bar names the file and line, and `Enter` opens a comment for it. A removed line is named by its old line number. Saved comments are counted in the title. `C` sends them all to the agent as one message, numbered, with `file:line` before each, then clears them. On a worktree row the first agent in that worktree gets them; without an agent the comments stay and `C` says so. Comments are kept while you look at the same row's diff and dropped when you open another row's diff or quit.

### Worktrees

`jumpmux worktree add <branch> [--detach] [--json]` adds a normal worktree. A new name creates the branch from the local default branch. An existing local branch is checked out, and a branch that exists only on a remote gets a local branch that tracks it, preferring `origin`. A branch already checked out in another worktree opens that worktree instead. A name that starts with a remote, such as `origin/feature`, is refused; type `feature` to use the remote branch. Without `--detach` or `--json`, it opens a tmux shell in a new worktree, or switches to a pane already open in an existing one. `--detach` prints its path, and `--json` returns the worktree resource with `source` set to `new`, `local`, `remote`, or `existing-worktree`.

In the dashboard, press `a` and type a branch name. As you type, the preview area shows the branch, the worktree path, and what `Enter` will do: `New branch from main`, `Uses the existing local branch`, `Tracks origin/<branch>`, or `Already checked out here`. In the last case the path is the existing worktree and `Enter` opens it. When `Enter` would fail, it says why instead: an invalid name, a name that starts with a remote, or a missing local default branch.

Worktree rebase and merge use native Git against the local default branch. Merge is fast-forward-only and runs in the worktree that has the default branch checked out. It requires both worktrees to be clean, preserves commits, and keeps the worktree. In a bare repository layout, the bare directory is not listed. Existing `worktree_backend` settings are unsupported and must be removed.

Before removing a worktree, jumpmux checks tmux and reads `git status`. If a tmux pane in any session has its directory inside the worktree, or sits in a window jumpmux opened for it, the confirmation lists each pane as `session:window.pane (window-name)` and only `Esc` works. Close those panes yourself; jumpmux does not close them, because that would kill what runs in them. The CLI refuses the removal with the same list, even with `--force`. A live Pi subagent working in the worktree blocks it the same way, as `Used by subagent reviewer`; jumpmux never stops it, so wait for it to finish. A clean worktree is removed with `Enter`, and the branch stays. If the worktree has changed or untracked files, the confirmation shows how many, and `Enter` does nothing:

- `s` saves the changes and untracked files with `git stash push --include-untracked`, then removes the worktree. The stash is shared by every worktree in the repository, so `git stash list` and `git stash pop` restore the changes anywhere.
- `F` removes the worktree with `git worktree remove --force` and deletes the changes. This cannot be undone.

Ignored files are not stashed; Git deletes them with the worktree. The confirmation counts them and names the first three, as in `Also deletes 2 ignored paths, never stashed: .env, node_modules/`. If the worktree changes after you confirm a clean removal, jumpmux stops and asks you to press `r` again. Inside the confirmation, `r` checks the worktree again, for example after you close a blocking pane or a subagent finishes. A worktree whose directory is gone has nothing to lose, so `Enter` removes its record. A locked worktree is refused; run `git worktree unlock` first.

The palette's "remove merged worktrees" removes every worktree whose pull request merged. The confirmation lists each one. A worktree with changed or untracked files, or one open in a tmux pane or used by a live subagent, is skipped and says why; jumpmux never stashes or discards in bulk. `Enter` removes the rest and keeps their branches. `D` also deletes each branch that still points at the commit that merged; a branch with later commits stays. Before each removal jumpmux reads the pull request again, from GitHub data at most a minute old. The primary, current, locked, and stale worktrees are never offered.

With `v r`, Tree also lists the worktrees of other repositories: those where an agent runs and those of configured sessions. The header then shows `all repos`, and the choice is kept for the next run. Actions run in the selected row's repository, including `a` and `c`. Each repository uses its own default branch, and jumpmux calls `gh pr list` once per listed repository.

## Sessions

Configure session locations and discovery commands in `$XDG_CONFIG_HOME/jumpmux/config.toml` or `~/.config/jumpmux/config.toml`. See [Configuration](configuration.md) for the schema and examples.

Type to search. `Ctrl+j`/`Ctrl+k` (or `Ctrl+n`/`Ctrl+p`) move, `Enter` or `O` opens, `P` switches to the previous session, and `Ctrl+r` kills a live session after `Enter` confirms. `Ctrl+f` cycles All, Live, Inactive, Configured, and Discovered; the pill names the filter, which resets when jumpmux exits. `Ctrl+g` switches between the grouped order and the order by when each session was last attached; the choice is kept between runs.

Each row shows a source mark, the name, the path, the marks of its agents from 80 columns, and when it was last attached. Source marks: `●` live, `○` configured and inactive, `·` discovered, `↓` remote and not cloned yet; with Nerd icons `` `` `` ``; in plain mode `L`, `C`, `R`, and `+`.

With `sessions.clone_root` set, a search also lists repositories of your gh account and its organizations that are not cloned yet. They show `remote, not cloned` in the path column. A session whose name contains the search sorts above them, so typing a name you have and pressing `Enter` opens it; a remote repository whose name contains the search sorts above looser matches. Forks are listed; archived repositories and names matching `sessions.exclude` are left out. On a remote row `Enter` asks to clone it into `<clone_root>/<host>/<owner>/<repo>`, and `Enter` again starts the clone. The status bar shows `Cloning owner/repo… 0:23` with the elapsed time until the clone finishes and the session opens. `Esc` shows `Stopping the clone…` until jumpmux has removed the partial directory, then returns to the search; `Ctrl+C` does the same, then quits. If the clone fails, the first `Esc` dismisses the error and keeps the search. jumpmux reads your account with `gh api user` and its organizations with `gh org list`, lists each one's repositories with `gh repo list` in the background, and keeps them for six hours in `~/.cache/jumpmux/remote_repositories.json`, readable only by you, and retries a failed listing after five minutes while keeping the last list. Leaving an organization drops its repositories at the next listing. Use `sessions.exclude` to hide an organization's repositories, as in `'^loadsmart-recruiting/'`. While the list is being fetched, a search shows `fetching repos` in the header and `Fetching GitHub repositories…` under the results. A listing error, such as gh being logged out, shows the same way while searching, as `repos unavailable` and the reason; it never hides the search or marks Sessions stale. jumpmux saves the list after each owner, so a dashboard closed mid-fetch keeps what arrived and later lists only the owners still missing. An owner with more than 2000 unarchived repositories is cut at 2000.

The preview captures the active pane every 500 ms, including alternate-screen programs such as `btop`. Inactive configured entries show a creation hint. Opening a row, adding a worktree, or switching to the previous session exits the dashboard; failures leave it open. Removing a live session does not delete its configured entry.

jumpmux merges rows with the same name, and drops a discovered directory that a configured entry already covers. Configured paths take precedence; live-only rows use the active pane path. Rows appear in three groups: live, configured, and discovered. Each group sorts by name. Searches sort by fuzzy match score.

## History

The History tab lists your past Pi sessions: the closed session files under `~/.pi/agent/sessions`, newest first. Live sessions are on the Tree tab, so they are left out until `Ctrl+f` includes them. It follows `PI_CODING_AGENT_SESSION_DIR`, `PI_CODING_AGENT_DIR`, and `sessionDir` in Pi's global `settings.json`.

Each row shows a mark, the title, the project, the short ID, and the age. The mark is the agent's state for a live session and `⑂` for a session forked from another. The ID is the first eight characters of the Pi session ID, which `jumpmux history open` and `pi --session` accept, and it can be searched. Terminals narrower than 70 columns hide it, and narrower than 56 the project. A closed session the agent never answered, not even with a tool call, is left out. The title is the name set with `/name`, else the first line of the first prompt. Sessions older than a month show a date, as in `Sep 28`, or `Sep 2023` for an earlier year.

Type to search. Every word must appear in the title, the first prompt, the last reply, or the folder; case does not matter. A session whose title has all the words sorts first, then the newest. While searching, `Ctrl+g` switches to newest first. A word that starts with `@` names the project instead of searching text: `@jumpmux` lists only that project's sessions, worktrees included, and `@jumpmux rebase` searches inside it. When no project has exactly that name, `@` matches projects whose name contains it, and `@~` is the home folder. `Ctrl+f` cycles Closed, All, Live, and Named; the pill names it. `Ctrl+a` switches between all projects and this project, which is the folder jumpmux started in and its `__worktrees`.

When [atuin](https://atuin.sh) captures threads (tested with 18.24), the tab also lists the Pi sessions it synced from your other machines. They are marked `↓` (`+` in plain mode), and the preview says `synced by atuin`. jumpmux reads them with `atuin threads list` in the background, at most every 30 seconds; when that fails, the header shows `atuin unavailable` and the last list stays. `Enter` or `Ctrl+o` on one that is not live first runs `atuin threads resume --print <id>`, which writes its session file under Pi's sessions folder; from then on it is a local session. The status bar shows `Restoring …` meanwhile, and `Esc` cancels. Its folder must exist at the same path on this machine. A session that already has a file here is listed from that file, without messages added on another machine since; `atuin threads resume <id>` catches it up. A tool that copies session files into Pi's sessions folder needs no support from jumpmux: those are local sessions.

The preview is titled with the project, and the branch when known. It shows the first prompt in up to two lines, the last reply in up to three lines without its bold, code, and leading list or heading marks, then one line with the tmux location of a live session, the message count, the age, `fork` for a session forked from another, and the folder. When the folder no longer exists, it says so before the path.

`Enter` on a live session jumps to its pane and never starts a second copy; jumpmux reads the live agents again first, and also finds a pane it opened for the session while Pi is still starting. On a closed one it opens a window in the project's tmux session, creating the session when needed, and runs the first word of `agent.command` with `--session <file>` in the session's folder. `Ctrl+o` does the same with `--fork <file>`, which continues in a new session file and leaves the original as it is. A session whose folder is gone is refused with the reason, since Pi resumes a session in its folder.

jumpmux reads the start of each file at once for the title, then reads new or changed files in full in the background for the name, the last reply, the model, and the message count. The header shows `indexing` meanwhile. A file that grew is read from where the last read stopped. The index is kept in `~/.cache/jumpmux/history.json`, readable only by you, because it holds prompts and replies. jumpmux lists them once at start, then only while the tab is open. [`history.exclude`](configuration.md) hides sessions by folder or title. jumpmux never changes what a session file holds; it only gives a file it had atuin restore the session's own date: rename and delete stay in Pi's `/resume`.

## Git

Agent rows read Git state from each agent's working directory. Git cells compactly show loading, dirty line counts, rebase or conflict state, and upstream ahead and behind counts.

jumpmux reads the default branch from local Git metadata: `origin/HEAD`, then local `main`, then local `master`. Base-dependent actions fail clearly when no usable local default branch exists; jumpmux does not fetch automatically.

`Space s` runs `git fetch` in the row's repository. The header shows `fetching` until it finishes. Fetch updates remote-tracking branches and the upstream ahead and behind counts. It does not move the local default branch that rebase, merge, and the branch diff compare with. Git runs without a terminal, so a fetch that needs a password or passphrase fails instead of prompting.

The diff view (`d`) opens on uncommitted changes. Press `b` to compare the working tree with the commit where the branch left the local default branch, which includes committed work, and `b` again to return. `[` and `]` jump to the previous and next file.

jumpmux loads `git_status_cache.json` before the first render, refreshes Git data in the background, and saves the cache on exit.

The worktree list is kept the same way, in `worktree_list_cache.json`, so worktree rows show on the first frame and the first listing then replaces them. A worktree removed since the last run can show for a moment. The cached list is used only for the scope it was saved in: the same launch folder, or any folder when `v r` shows all repositories. In that scope, a new agent in another repository lists that repository's worktrees at once.

Background refreshes run only while the dashboard is on screen: the terminal has focus and the dashboard's tmux window is the active window of an attached session. For terminal focus tracking inside tmux, set `set -g focus-events on`. The Tree tab refreshes the selected row and rows with agents every 5 seconds and every other row every 30 seconds. The Sessions and History tabs refresh no Git data.

## Pull requests

PR cells show `#number` and the check state: `✓` success, `✗` failure, and a spinner while pending; a draft adds `◌`. Previews list up to three failed checks.

For an agent, jumpmux asks `gh pr list --head <branch>` for that branch alone, and reuses a repository-wide list when worktree rows fetched one in the last minute. Worktree rows list a repository's newest 100 PRs at once. Git cells never wait for GitHub: local Git loads in milliseconds and shows first, and the PR follows. jumpmux matches fork PRs against the branch's upstream repository and prefers an open PR. It loads `pr_status_cache.json` before the first render and keeps cached data when GitHub is unavailable.

## Themes and glyphs

`v t` opens the theme picker:

`default`, `emberforge`, `glacier-signal`, `obsidian-pop`, `slate-garden`, `phosphor-arcade`, `lasergrid`, `mossfire`, `night-sorbet`, `graphite-code`, `festival-circuit`, `teal-drift`, `catppuccin-latte`, `catppuccin-frappe`, `catppuccin-macchiato`, `catppuccin-mocha`

Type to filter, `Enter` applies, and `Esc` restores the previous theme. Built-in themes adapt to the terminal profile; Catppuccin themes use fixed palettes. jumpmux saves the theme in its configuration file. Every theme fills the same roles: the accent marks the cursor, jump digits, and keys; yellow, green, cyan, and red mark only states.

`v g` cycles the glyph set and saves it as `glyphs`: `unicode`, the default, which needs no special font; `nerd`, for Nerd Font icons; and `ascii`: `?` question, `*` unseen, a turning `|/-\` for working, `.` idle, `x` stale, `-` worktree. `JUMPMUX_PLAIN=1` uses ASCII for one launch.
