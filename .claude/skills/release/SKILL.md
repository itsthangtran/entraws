---
name: release
description: Release a new version of entraws to npm and GitHub.
argument-hint: "[patch|minor|major]"
disable-model-invocation: true
---

# Release entraws

The argument is the version bump. Without one, propose a bump from the commits since the last tag and ask.

## Find where to start

Fetch `main` and tags. Compare the version in `package.json` on `origin/main`, the newest `v*` tag, `npm view entraws version`, and the newest GitHub Release. If a release is unfinished, continue it from its first missing step. Never start a second one.

## Before the tag

1. Require a clean worktree and an Apple Silicon Mac (`uname -m` prints `arm64`). CI does not cover it.
2. Create the branch `release-X.Y.Z` from `origin/main`. Run `npm ci`, then the checks in AGENTS.md.
3. Run `npm version <bump> --no-git-tag-version`, commit `chore: release X.Y.Z`, and open a pull request.
4. When `ci-ok` is green, merge by rebase. Pull `main` and wait until CI is green on the merged commit.
5. Draft the release notes for users: what changed, and what they must do. Leave out internal changes.

## Ask once

Show the version, the commit on `main`, the check results and the notes. Say that a pushed tag cannot be moved or deleted. Continue only after a clear yes. If `main` moved since then, ask again.

## After the yes

1. Run `git tag -a vX.Y.Z -m vX.Y.Z <commit>` and `git push origin vX.Y.Z`. Wait for the Release workflow.
2. Ask the maintainer to run `npm stage list entraws`, then `npm stage approve <stage-id>`. Never ask for the 2FA code. Stop here until they say it is done.
3. Check that `npm view entraws version` prints X.Y.Z.
4. Run `gh release create vX.Y.Z --verify-tag` with the approved notes.

## If something fails

- Before the tag: fix it through a pull request, then start again from the checks.
- The Release workflow failed for a temporary reason: `gh run rerun <run-id> --failed`.
- The tagged code is wrong: the maintainer rejects the staged package if there is one. Release a new patch version. Never move the tag or turn off a ruleset.
