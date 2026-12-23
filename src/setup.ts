import { execSync } from "node:child_process";
import {
	mkdirSync,
	readFileSync,
	realpathSync,
	statSync,
	writeFileSync,
} from "node:fs";
import { dirname, join } from "node:path";
import { isSafeProfileName, parseLine, UserError } from "./config.ts";
import { hasCode, writeAtomically } from "./files.ts";

export interface SetupOptions {
	home: string;
	nodePath: string;
	cliPath: string;
	configFile: string;
	credentialsFile: string;
	dryRun: boolean;
}

interface Section {
	header: string;
	lines: string[];
}

const WINDOWS = process.platform === "win32";
const RUNNABLE_HOME = WINDOWS
	? /^[A-Za-z0-9_:\\.~+@-]+$/
	: /^[^\s'"$;&|<>()`*?\\]+$/;
const PRINTABLE_ASCII = /^[\x20-\x7e]+$/;
const TEMPORARY_KEY =
	/^aws_(access_key_id|secret_access_key|session_token|security_token|expiration)$/;

type ProfileState = "changed" | "unchanged" | "foreign" | "unsafe";

function shellQuote(value: string): string {
	return `'${value.replaceAll("'", "'\\''")}'`;
}

function launcherPath(home: string): string {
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

function usablePath(path: string, allowed: RegExp): string {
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

function readFile(path: string): string {
	const bytes = readFileSync(path);
	const text = bytes.toString("utf8");
	if (!Buffer.from(text).equals(bytes)) {
		throw new UserError(`${path} is not UTF-8 text.`);
	}
	return text;
}

function splitSections(text: string): Section[] {
	const sections: Section[] = [{ header: "", lines: [] }];
	for (const line of text.match(/[^\n]*\n|[^\n]+$/g) ?? []) {
		const header = parseLine(line)?.header;
		if (header !== undefined) sections.push({ header, lines: [] });
		sections.at(-1)?.lines.push(line);
	}
	return sections;
}

function joinSections(sections: Section[]): string {
	return sections.flatMap((section) => section.lines).join("");
}

function keyOf(line: string): string | undefined {
	const parsed = parseLine(line);
	return parsed?.header === undefined ? parsed?.key : undefined;
}

function findValue(section: Section, key: string): string | undefined {
	for (const line of section.lines) {
		const parsed = parseLine(line);
		if (parsed && parsed.header === undefined && parsed.key === key) {
			return parsed.value;
		}
	}
	return undefined;
}

function profileName(header: string): string | undefined {
	return header === "default" ? header : /^profile (.+)$/.exec(header)?.[1];
}

function lineEnding(line: string): string {
	return /\r?\n$/.exec(line)?.[0] ?? "";
}

/** The end of the last key, including the indented lines that belong to it. */
function endOfKeys(section: Section): number {
	const last = section.lines.findLastIndex(
		(line) => parseLine(line) !== undefined || /^\s+\S/.test(line),
	);
	return last + 1;
}

function setCredentialProcess(section: Section, value: string): ProfileState {
	const { lines } = section;
	const wanted = `credential_process = ${value}`;
	const current = findValue(section, "credential_process");
	if (current === value) return "unchanged";
	if (current !== undefined) {
		if (!/\bentraws\b.* credentials --profile /.test(current)) return "foreign";
		const index = lines.findIndex((line) =>
			/^credential_process\s*=/.test(line),
		);
		lines[index] = wanted + lineEnding(lines[index] ?? "");
		return "changed";
	}
	const end = endOfKeys(section);
	const previous = lines[end - 1] ?? "";
	const ending = lineEnding(previous);
	if (ending) lines.splice(end, 0, wanted + ending);
	else {
		const separator = lineEnding(lines[0] ?? "") || "\n";
		lines.splice(end - 1, 1, previous + separator, wanted);
	}
	return "changed";
}

function migrateConfig(text: string, launcher: string) {
	const sections = splitSections(text);
	const states = new Map<string, ProfileState>();
	for (const section of sections) {
		const name = profileName(section.header);
		if (
			name === undefined ||
			!findValue(section, "azure_tenant_id") ||
			!findValue(section, "azure_app_id_uri")
		) {
			continue;
		}
		states.set(
			name,
			isSafeProfileName(name)
				? setCredentialProcess(
						section,
						`${launcher} credentials --profile ${name}`,
					)
				: "unsafe",
		);
	}
	const hasPassword = sections.some((section) =>
		findValue(section, "azure_default_password"),
	);
	return { text: joinSections(sections), states, hasPassword };
}

function removeTemporaryKeys(text: string, migrated: Set<string>) {
	const removed = new Set<string>();
	const kept = new Set<string>();
	const sections = splitSections(text);
	for (const section of sections) {
		const name = section.header;
		if (!migrated.has(name)) continue;
		if (findValue(section, "aws_session_token")) {
			const left = section.lines.filter(
				(line) => !TEMPORARY_KEY.test(keyOf(line) ?? ""),
			);
			if (left.every((line) => keyOf(line) === undefined)) {
				left.shift();
				while (left[0]?.trim() === "") left.shift();
			}
			section.lines = left;
			removed.add(name);
		} else if (findValue(section, "aws_access_key_id")) {
			kept.add(name);
		}
	}
	return { text: joinSections(sections), removed, kept };
}

function readOptional(path: string): string | undefined {
	try {
		return readFile(path);
	} catch (error) {
		if (hasCode(error, "ENOENT")) return undefined;
		throw error;
	}
}

/** Leaves saved passwords out, so deleting one from the config deletes it for good. */
function backUp(path: string, text: string): string {
	const backup = `${path}.before-entraws`;
	const safe = (text.match(/[^\n]*\n|[^\n]+$/g) ?? [])
		.filter((line) => keyOf(line) !== "azure_default_password")
		.join("");
	try {
		writeFileSync(backup, safe, { flag: "wx", mode: 0o600 });
		return `Backup: ${backup}`;
	} catch (error) {
		if (!hasCode(error, "EEXIST")) throw error;
	}
	return `Earlier backup kept: ${backup}`;
}

function replaceFile(path: string, text: string): void {
	const target = realpathSync(path);
	writeAtomically(target, text, statSync(target).mode & 0o777);
}

export function setup(options: SetupOptions): string[] {
	const { nodePath, cliPath, configFile, credentialsFile, dryRun } = options;
	if (/[\\/]_npx[\\/]/.test(cliPath)) {
		throw new UserError("Install it first: npm install -g entraws");
	}
	const home = usablePath(options.home, RUNNABLE_HOME);
	const before = readOptional(configFile);
	if (before === undefined) {
		throw new UserError(`${configFile} does not exist.`);
	}
	const config = migrateConfig(before, launcherPath(home));
	const migrated = new Set<string>();
	for (const [name, state] of config.states) {
		if (state === "changed" || state === "unchanged") migrated.add(name);
	}
	const keysBefore = readOptional(credentialsFile);
	const keys = removeTemporaryKeys(keysBefore ?? "", migrated);

	const report: string[] = [];
	if (dryRun) report.push("Dry run: nothing is written.");
	if (config.states.size === 0) {
		report.push(`No aws-azure-login profile in ${configFile}.`);
	}
	const messages: Record<ProfileState, string> = {
		changed: dryRun ? "would use entraws" : "now uses entraws",
		unchanged: "already uses entraws",
		foreign: "left alone, it has another credential_process",
		unsafe: "skipped, use letters, digits and _ . @ - only in the name",
	};
	for (const [name, state] of config.states) {
		const parts = [messages[state]];
		if (keys.removed.has(name)) {
			const verb = dryRun ? "would remove" : "removed";
			parts.push(`${verb} its temporary keys from ${credentialsFile}`);
		}
		if (keys.kept.has(name)) {
			parts.push(
				`${name} still uses the keys in ${credentialsFile}; they win over entraws`,
			);
		}
		report.push(`${name}: ${parts.join("; ")}`);
	}
	if (config.hasPassword) {
		report.push(
			`Warning: ${configFile} contains azure_default_password. entraws never reads it; delete it.`,
		);
	}
	if (dryRun) return report;

	if (migrated.size > 0) writeLauncher(home, nodePath, cliPath);
	if (config.text !== before) {
		report.push(backUp(configFile, before));
		replaceFile(configFile, config.text);
	}
	if (keysBefore !== undefined && keys.text !== keysBefore) {
		try {
			replaceFile(credentialsFile, keys.text);
		} catch (error) {
			throw new UserError(
				`${configFile} is updated, but ${credentialsFile} is not: ${(error as Error).message}\nIts keys win over entraws. Fix the problem, then run entraws setup again.`,
			);
		}
	}
	return report;
}
