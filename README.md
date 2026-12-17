# jumpmux

jumpmux brings Git worktrees, Pi agents, and tmux sessions into one TUI for navigation and management.

Inspired by [workmux](https://github.com/raine/workmux) and [sesh](https://github.com/joshmedeski/sesh).

## Features

<details>
<summary><strong>Tree</strong></summary>

See every Pi agent and worktree in one list, one row each, grouped by project. A shape marks each agent's state, so the agents that ask or finished stand out without color or a special font. Filter to the agents that need you, fold projects, switch to a three-column board, peek at a pane, send an agent a message, or comment on its diff. `Space` shows the row's actions and `:` finds any action by name.

</details>

<details>
<summary><strong>History</strong></summary>

Find any past Pi session: search titles, first prompts, and last replies, then resume or fork it in its project's tmux session.

</details>

<details>
<summary><strong>Sessions</strong></summary>

Search configured locations, discovered repositories, live tmux sessions, and uncloned GitHub repositories, with the state of each session's agents.

</details>

## Requirements

- Go 1.24+ to install from source
- git
- tmux
- [Pi](https://pi.dev) 0.84.4+
- Optional: [Nerd Font](https://www.nerdfonts.com/), [GitHub CLI](https://cli.github.com/)

## Install

Download the Linux or macOS archive for your amd64 or arm64 system from [GitHub Releases](https://github.com/raphapr/jumpmux/releases), extract `jumpmux` into your `PATH`, then run:

```console
jumpmux setup
```

To install from source instead:

```console
go install github.com/raphapr/jumpmux@latest
jumpmux setup
```

`jumpmux setup` installs or updates `jumpmux-status.ts` in Pi's global extensions directory. Run it again after upgrading jumpmux, then restart Pi or run `/reload` in each open Pi session.

The extension reports each pane's lifecycle state for the dashboard.

## Quick start

```console
jumpmux
```

## Documentation

- [Dashboard](docs/dashboard.md): keys, actions, previews, Git status, pull requests, and themes
- [Command line](docs/cli.md): commands and confirmation behavior
- [Configuration](docs/configuration.md): config file reference, backends, previews, sessions, and agent attention
- [Development](docs/development.md): source layout and release process

## Scope

jumpmux is a opinionated TUI for navigating and managing Git worktrees, Pi agents, and tmux sessions. It reads related state, switches sessions, manages worktrees, and opens PRs.

It does not orchestrate agents or multi-agent workflows. Also, it supports only Pi as AI agent and tmux as terminal multiplexer.
