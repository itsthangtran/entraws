import { readFileSync, realpathSync, statSync, writeFileSync } from "node:fs";
import { isSafeProfileName } from "./config.ts";
import { UserError } from "./errors.ts";
import { hasCode, writeAtomically } from "./files.ts";
import {
	endOfKeys,
	findValue,
	joinSections,
	keyOf,
	lineEnding,
	type Section,
	splitSections,
} from "./ini.ts";
import {
	launcherPath,
	RUNNABLE_HOME,
	usablePath,
	writeLauncher,
} from "./launcher.ts";

export interface SetupOptions {
	home: string;
	nodePath: string;
	cliPath: string;
	configFile: string;
	credentialsFile: string;
	dryRun: boolean;
}

const TEMPORARY_KEY =
	/^aws_(access_key_id|secret_access_key|session_token|security_token|expiration)$/;

type ProfileState = "changed" | "unchanged" | "foreign" | "unsafe";

function readFile(path: string): string {
	const bytes = readFileSync(path);
	const text = bytes.toString("utf8");
	if (!Buffer.from(text).equals(bytes)) {
		throw new UserError(`${path} is not UTF-8 text.`);
	}
	return text;
}

function profileName(header: string): string | undefined {
	return header === "default" ? header : /^profile (.+)$/.exec(header)?.[1];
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
