# Working on gh-dojo

The docs are the specification. Read the sections relevant to your change.

- See [CONTRIBUTING.md](CONTRIBUTING.md) for design principles, requests
  and retries, past decisions and package layout.
- See [commands](docs/commands.md) for command behavior,
  [configuration](docs/configuration.md) for the process, checks, effects
  and presets, and [output](docs/output.md) for exit codes, batches and JSON.
- Keep plans and open questions on the board. Use milestones for stages
  and the `question` label for open questions.

## Worktrees and checks

- Before editing in the main checkout, create a separate Git worktree
  on a `codex/` branch from local `main`. Reuse a dedicated worktree
  if already in one. Parallel sessions each need their own checkout.
- Check that `git merge-base --is-ancestor main HEAD` succeeds before
  reporting a branch ready. Edit or merge into `main` only on explicit
  request. Push only with the user's approval.
- Run `go test ./...` for Go changes and `make check` for the local CI suite.
- For issues and board work, load the [gh-dojo skill](.agents/skills/gh-dojo/SKILL.md)
  and use the installed `gh dojo`. To update both skills, edit
  `.github/dojo.toml` or `.github/dojo-notes.md` and run `make agent`.
