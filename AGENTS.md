# entraws

CLI that signs in to AWS through Entra ID in the user's own browser. See README.md for behavior.

## Rules

- No runtime dependencies. The README promises this and CI checks it.
- Never use, log or store a password or MFA code. Keep the test "never receives a password typed in the browser".
- Never write AWS keys to a plain file. They go through `src/store.ts`.
- Talk to the browser over the pipe, never a network port.
- Node runs the tests straight from `.ts` files, so use only erasable TypeScript syntax and `.ts` import paths.
- Changes must work on macOS, Windows and Linux, from Node 22.18.
- When behavior changes, update README.md, including Limits and Security.

## Check

`npm run check && npm run build && npm test`

## Changes

`main` accepts only pull requests with a green `ci-ok`, merged by rebase. Never push to it directly.

## Release

Only when the maintainer asks.

1. On an Apple Silicon Mac, run the checks above. CI does not cover it.
2. On a branch, run `npm version <patch|minor|major> --no-git-tag-version`, commit `chore: release X.Y.Z` and merge it through a pull request.
3. Pull `main` and wait until CI is green on its newest commit. The rebase gave it a new SHA, so never tag the branch commit.
4. Tag that commit: `git tag -a vX.Y.Z -m vX.Y.Z && git push origin vX.Y.Z`. This stages the package on npm. A pushed `v*` tag cannot be moved or deleted.
5. The maintainer approves it with 2FA: `npm stage list entraws`, then `npm stage approve <stage-id>`.
6. Check that `npm view entraws version` shows X.Y.Z.
7. Create the GitHub Release with notes for users: what changed, and what they must do.
