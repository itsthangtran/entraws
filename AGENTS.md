# entraws

CLI that signs in to AWS through Entra ID in the user's own browser. See README.md for behavior.

## Rules

- No third-party code: only the standard library, and `golang.org/x/sys` in `_windows.go` files. The README promises this and CI checks it.
- Never use, log or store a password or MFA code. Keep the test "never receives a password typed in the browser".
- Never write AWS keys to a plain file. They go through `internal/secret`.
- Talk to the browser over the pipe, never a network port.
- Keep `npm/out/cli.js`. Launchers made by version 1.1.0 start that path.
- Changes must work on macOS, Windows and Linux, with the Go version in `go.mod`.
- When behavior changes, update README.md, including Limits and Security.

## Check

`go vet ./... && golangci-lint run && go test ./...`

## Changes

`main` accepts only pull requests with a green `ci-ok`, merged by rebase. Never push to it directly.

## Release

Release only through the release skill, when the maintainer runs it.
