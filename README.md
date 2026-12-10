# jumpmux

jumpmux brings Git worktrees, Pi agents, and tmux sessions into one TUI for navigation and management.

Inspired by [workmux](https://github.com/raine/workmux) and [sesh](https://github.com/joshmedeski/sesh).

## Features

<details>
<summary><strong>Agents</strong></summary>

Open Pi panes with Project, Branch, Git, PR, Where, Status, and Title columns. Idle agents are dim, so the ones that work or need you stand out.

![Agents tab showing Pi agent status and a live pane preview](docs/images/agents.png)

</details>

<details>
<summary><strong>Worktrees</strong></summary>

Find any past Pi session in the History tab: search titles, first prompts, and last replies, then resume or fork it in its project's tmux session.

View worktrees from the current repository with Project, Worktree, Git, PR, Mux, Age, and Agent columns.

![Worktrees tab showing repository status and Git history](docs/images/worktrees.png)

</details>

<details>
<summary><strong>Sessions</strong></summary>

Browse configured locations, discovered repositories, and live tmux sessions with Session, Path, Agent, Windows, and Last-attached columns.

![Sessions tab showing configured and live tmux sessions](docs/images/sessions.png)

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
