# gh-dojo project notes

- Use `ready` only after tests pass and the change lands on main. Include the commit in `--comment` when useful.
- Use `done` only with user approval after release. Reserve `shipped N --comment "v0.4.1"` for issues opened after shipping.
- Before releasing, read "Releases" in `CONTRIBUTING.md`. Show `gh dojo release main --verb done --dry-run` and `script/release-notes.sh HEAD` output. Ask for the tag. On approval run `make release TAG=vX.Y.Z` in the background. Retry failures with the same tag.
- For user-visible changes add `Changelog: <kind>: <text>` to the commit message. Describe the change in user terms using `breaking`, `added`, `changed` or `fixed`. Omit for internal changes.
- Immediately report any gh-dojo inconvenience (unclear errors, extra steps, missing flags, misleading help, workarounds), then resume the task.

  ```sh
  gh dojo new "<inconvenience>" --type dogfood --body "What I did: … What I expected: … What I got: …"
  ```

- Only on the user's decision, use `gh issue close N --reason "not planned"` for unwanted or duplicate issues, or `gh issue reopen N` to reopen.
- `gh dojo --version` shows the installed release. Local changes reach `gh dojo` only after merge and release.
