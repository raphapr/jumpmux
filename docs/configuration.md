# Configuration

jumpmux reads `$XDG_CONFIG_HOME/jumpmux/config.toml`, which defaults to `~/.config/jumpmux/config.toml` on Linux and macOS:

```toml
theme = "default"
default_scope = "all"
glyphs = "unicode"

[preview]
tree = true
sessions = true
history = true

[history]
exclude = ['/\.orca/bots/']

[sessions]
exclude = []
discovery_command = ["ghq", "list", "-p"]
clone_root = "~/repos"

[[sessions.entries]]
name = "api"
path = "~/src/api"

[agent]
command = ["pi", "--name", "{branch}", "@{prompt_file}"]
name_command = ["pi", "-p", "--no-session", "--no-tools", "--no-extensions", "--no-skills", "--no-context-files", "--no-prompt-templates", "--no-mcp", "--offline"]
```

- `theme` accepts any scheme listed in [Themes and glyphs](dashboard.md#themes-and-glyphs).
- `default_scope` accepts `all` or `session`.
- `glyphs` accepts `unicode`, `nerd`, or `ascii` and defaults to `unicode`, which needs no special font. The older `nerdfont` key is still read when `glyphs` is not set: `true` means `nerd`, `false` means `ascii`.
- `[preview]` controls the automatic preview of `tree`, `sessions`, and `history`. Each defaults to `true`. On Tree, the preview takes only rows the list does not use, or sits beside the list from 160 columns; `p` peeks with it off.
- Older files may still hold `[preview] agents`, `[preview] worktrees`, and `[columns]`. jumpmux reads them so the file loads, and ignores them: the Tree tab replaced the Agents and Worktrees tables and has fixed columns.
- `history.exclude` hides Pi sessions from the [History](dashboard.md#history) tab and `jumpmux history list`. Each regular expression is matched against the session's folder and its title, so `'/\.orca/bots/'` hides scheduled bot runs. Default: none.
- `sessions.exclude` accepts regular expressions. Use `^name$` for an exact match.
- `sessions.discovery_command` runs the first array value as an executable and passes the rest as arguments. The command must print one absolute, existing directory per line. jumpmux expands a leading `~` in the executable path and runs the command without a shell. If the command fails, configured and live sessions still load and the error appears in the footer.
- `sessions.clone_root` turns on cloning. Repositories go to `<clone_root>/<host>/<owner>/<repo>`, the ghq layout, with the host taken from the repository, such as `github.com`. It must be absolute or start with `~`. No default. With it set, the [Sessions](dashboard.md#sessions) search also offers repositories of your gh account and its organizations that are not cloned yet.
- Each `sessions.entries` item needs a unique name and an existing path. Paths support environment variables and a leading `~`. Unknown session keys cause an error.
- `[agent]` configures [`agent new`](cli.md#start-an-agent-from-a-prompt). The values above are the defaults.
  - `agent.command` starts the agent. It accepts `{prompt}`, `{prompt_file}`, `{branch}`, and `{session}` placeholders; `{session}` is the project's tmux session name. Without a prompt, arguments that contain `{prompt}` or `{prompt_file}` are dropped. If no argument references the prompt, jumpmux appends the prompt text as the last argument.
  - `agent.name_command` chooses the branch name. jumpmux appends one argument with naming instructions and the prompt, then reads the last output line. It must be `<type>/<kebab-slug>`, at most 40 characters, where `<type>` is a commit type such as `feat` or `fix`. To use a smaller model, add `"--model", "anthropic/claude-haiku-4-5"` or another model from `pi --list-models`.
  - Both commands run without a shell. A leading `~` in the executable is expanded. An empty array, an unknown placeholder, or an unbalanced brace in `agent.command` is an error.
- tmux 3.6 and older replace `.` and `:` in session names with `_`, so jumpmux does the same for configured and discovered names on every tmux version. `jumpmux session open my.project` still finds `my_project`.

jumpmux uses native Git for worktree actions. It creates branches under `<repo>__worktrees/` from the local default branch and keeps branches after worktree removal. Existing `worktree_backend` settings are no longer supported; remove that key from the configuration file.

`v t`, `v s`, and `v g` save `theme`, `default_scope`, and `glyphs`, and `Ctrl+t` or `v p` saves the tab's `[preview]` key. Write `[preview]` as a table: jumpmux cannot save into an inline table or dotted keys, and says so. jumpmux validates the configuration before mutations and asks for confirmation before removal. It rejects the primary worktree and worktrees used by tmux panes. Locked and prunable worktrees have separate indicators. You can erase an unlocked stale record with `Space e`; other stale records stay.

Earlier macOS releases read `~/Library/Application Support/jumpmux/config.toml`. If you have that file, move it to `~/.config/jumpmux/config.toml`.

The Tree tab's board, row density, filter, repository scope, and folded projects, and the preview size, are not configuration. jumpmux keeps them between runs in `$XDG_STATE_HOME/jumpmux/settings.json`, by default `~/.local/state/jumpmux/settings.json`. Delete the file to start from the defaults.
