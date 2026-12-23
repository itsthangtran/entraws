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

Release only through the release skill, when the maintainer runs it.
