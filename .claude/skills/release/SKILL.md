---
name: release
description: Release a new version of entraws to npm, GitHub and Homebrew.
argument-hint: "[patch|minor|major]"
disable-model-invocation: true
---

# Release entraws

The argument is the version bump. Without one, propose a bump from the commits since the last tag and ask.

## Find where to start

Fetch `main` and tags. Compare these versions:

- `git show origin/main:npm/package.json | jq -r .version`
- the newest `v*` tag
- `npm view entraws version`
- the newest GitHub Release in `gh release list`. A draft is an unfinished release, except a draft named `Rehearsal, delete me`.
- the `url` line of `Formula/entraws.rb` in `itsthangtran/homebrew-tap`

If a release is unfinished, continue it from its first missing step. After the tag, repeat step 2 first, because the later steps use its files. Never start a second one.

## Before the tag

1. Require a clean worktree and an Apple Silicon Mac (`uname -m` prints `arm64`). CI does not cover it. Require that `itsthangtran/homebrew-tap` exists and has a `main` branch.
2. Create the branch `release-X.Y.Z` from `origin/main`. Compare `toolchain` in `go.mod` with the newest patch of the same Go version, for example 1.27: `curl -s 'https://go.dev/dl/?mode=json&include=all' | jq -r '.[] | select(.stable) | .version' | grep '^go1\.27'`. If it is older, run `go get toolchain@goA.B.C`, and ask the maintainer to try a real sign-in and a renewal with a build of this branch.
3. Run `(cd npm && npm version <bump> --no-git-tag-version)` and set the same version in the download example of README.md. Then run the checks in AGENTS.md.
4. Commit `chore: release X.Y.Z` and open a pull request. Run `gh workflow run vuln.yml --ref release-X.Y.Z`.
5. When `ci-ok` and that run are green, merge by rebase. Pull `main` and wait until CI is green on the merged commit.
6. Draft the release notes for users: what changed, and what they must do. Leave out internal changes.

## Ask once

Show the version, the commit on `main`, the check results and the notes. Say that a pushed tag cannot be moved or deleted. Continue only after a clear yes. If `main` moved since then, ask again.

## After the yes

1. Run `git tag -a vX.Y.Z -m vX.Y.Z <commit>` and `git push origin vX.Y.Z`. Wait for the workflows Release and GitHub Release.
2. Check that npm and GitHub got the same six programs. All six lines must say `OK`:

   ```sh
   check=/tmp/entraws-release-X.Y.Z
   rm -rf "$check" && mkdir "$check"
   run=$(gh run list --workflow release.yml --branch vX.Y.Z --limit 1 --json databaseId -q '.[0].databaseId')
   gh run download "$run" --name package --dir "$check"
   gh release download vX.Y.Z --pattern SHA256SUMS --dir "$check"
   tar -xzf "$check"/entraws-X.Y.Z.tgz -C "$check"
   (cd "$check/package/bin" && grep / ../../SHA256SUMS | shasum -a 256 -c -)
   ```

3. The `publish` job of the Release run prints the stage id: `gh run view "$run" --log | grep 'staged with id'`. Ask the maintainer to run `npx -y npm@latest login`, `npx -y npm@latest stage view <stage-id>` and, if the version and the `shasum` of `entraws-X.Y.Z.tgz` match, `npx -y npm@latest stage approve <stage-id>`. Older npm versions have no `stage` command. Never ask for the 2FA code. Stop here until they say it is done.
4. Check that `npm view entraws version` prints X.Y.Z, and that `npm view entraws@X.Y.Z dist.shasum` equals `shasum /tmp/entraws-release-X.Y.Z/entraws-X.Y.Z.tgz`.
5. Publish the draft with the approved notes: `gh release edit vX.Y.Z --draft=false --latest --notes-file <file>`.
6. Check the source archive for Homebrew. `diff` must print nothing:

   ```sh
   check=/tmp/entraws-release-X.Y.Z
   curl -fsSL -o "$check/source.tar.gz" https://github.com/itsthangtran/entraws/archive/refs/tags/vX.Y.Z.tar.gz
   mkdir "$check/github" "$check/git"
   tar -xzf "$check/source.tar.gz" -C "$check/github"
   git archive --prefix=entraws-X.Y.Z/ <approved commit> | tar -x -C "$check/git"
   diff -r "$check/github" "$check/git"
   shasum -a 256 "$check/source.tar.gz"
   ```

7. In a clone of `itsthangtran/homebrew-tap`, write `Formula/entraws.rb` from `packaging/homebrew/entraws.rb`: replace `@VERSION@` with X.Y.Z and `@SHA256@` with the sum above. Open a pull request there and merge it.
8. Run `brew update && brew install itsthangtran/tap/entraws` (`brew upgrade` if it is installed). `$(brew --prefix)/bin/entraws --version` must print X.Y.Z, and `brew test itsthangtran/tap/entraws` must pass.

## If something fails

- Before the tag: fix it through a pull request, then start again from the checks.
- A workflow failed for a temporary reason, such as no free macOS runner: `gh run rerun <run-id> --failed`. If GitHub Release already made a draft, delete that draft first.
- The programs differ, or the tagged code is wrong: the maintainer rejects the staged package if there is one. Delete the draft with `gh release delete vX.Y.Z` and keep the tag. Release a new patch version. Never move the tag or turn off a ruleset.
- A published version is bad: release a new patch, then ask the maintainer to run `npm deprecate entraws@X.Y.Z "<reason>"`.
- Only the formula is wrong: fix it with a pull request in the tap.
