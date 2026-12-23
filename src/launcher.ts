import { execSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { UserError } from "./errors.ts";
import { writeAtomically } from "./files.ts";

const WINDOWS = process.platform === "win32";
export const RUNNABLE_HOME = WINDOWS
	? /^[A-Za-z0-9_:\\.~+@-]+$/
	: /^[^\s'"$;&|<>()`*?\\]+$/;
const PRINTABLE_ASCII = /^[\x20-\x7e]+$/;

function shellQuote(value: string): string {
	return `'${value.replaceAll("'", "'\\''")}'`;
}

export function launcherPath(home: string): string {
	return join(home, ".entraws", "bin", WINDOWS ? "entraws.cmd" : "entraws");
}

/** The 8.3 name, or the same path when the drive has none. */
function shortPath(path: string): string {
	return execSync('for %I in ("%ENTRAWS_PATH%") do @echo %~sI', {
		encoding: "utf8",
		env: { ...process.env, ENTRAWS_PATH: path },
		windowsHide: true,
	}).trim();
}

export function usablePath(path: string, allowed: RegExp): string {
	if (allowed.test(path)) return path;
	const short = WINDOWS ? shortPath(path) : path;
	if (allowed.test(short)) return short;
	throw new UserError(
		`This path contains a space, a quote or a special character, so AWS tools cannot run entraws from it: ${path}`,
	);
}

export function writeLauncher(
	home: string,
	nodePath: string,
	cliPath: string,
): void {
	const path = launcherPath(home);
	mkdirSync(dirname(path), { recursive: true, mode: 0o700 });
	writeAtomically(
		path,
		WINDOWS ? cmdLauncher(nodePath, cliPath) : shLauncher(nodePath, cliPath),
		0o755,
	);
}

function cmdLauncher(nodePath: string, cliPath: string): string {
	const quoted = (path: string) =>
		usablePath(path, PRINTABLE_ASCII).replaceAll("%", "%%");
	return `@echo off
setlocal
set "node=${quoted(nodePath)}"
set "cli=${quoted(cliPath)}"
if not exist "%node%" for %%i in (node.exe) do set "node=%%~$PATH:i"
if not exist "%node%" goto missing
if not exist "%cli%" goto missing
"%node%" --disable-warning=ExperimentalWarning "%cli%" %*
exit /b %errorlevel%
:missing
echo entraws: run npm install -g entraws ^&^& entraws setup>&2
exit /b 1
`.replaceAll("\n", "\r\n");
}

function shLauncher(nodePath: string, cliPath: string): string {
	return `#!/bin/sh
node=${shellQuote(nodePath)}
cli=${shellQuote(cliPath)}
[ -x "$node" ] || node=$(command -v node)
if [ -z "$node" ] || [ ! -f "$cli" ]; then
	echo "entraws: run npm install -g entraws && entraws setup" >&2
	exit 1
fi
exec "$node" --disable-warning=ExperimentalWarning "$cli" "$@"
`;
}
