#!/usr/bin/env -S node --disable-warning=ExperimentalWarning
import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { parseArgs } from "node:util";
import { captureSaml } from "./browser.ts";
import { readProfile, UserError } from "./config.ts";
import { buildLoginUrl, chooseRole, parseRoles } from "./saml.ts";
import { assumeRole } from "./sts.ts";

const USAGE = `Usage: entraws <command> [options]

Commands:
  login       Sign in through your browser

Options:
  --profile   AWS profile name (default: AWS_PROFILE, then "default")
  --version   Print the version
  --help      Print this help
`;

function version(): string {
	const file = new URL("../package.json", import.meta.url);
	return JSON.parse(readFileSync(file, "utf8")).version;
}

function usageError(message: string): number {
	process.stderr.write(`${message}\n\n${USAGE}`);
	return 2;
}

function parse() {
	return parseArgs({
		allowPositionals: true,
		options: {
			headless: { type: "boolean" },
			help: { type: "boolean" },
			profile: { type: "string" },
			version: { type: "boolean" },
		},
	});
}

async function login(profileName: string, headless: boolean): Promise<number> {
	const profile = readProfile(profileName, process.env);
	const requestId = randomUUID();
	const saml = await captureSaml({
		url: buildLoginUrl(profile, requestId, new Date()),
		requestId,
		headless,
		timeoutMs: headless ? 10_000 : 300_000,
		userDataDir: join(homedir(), ".entraws", "chrome"),
	});
	const role = chooseRole(parseRoles(saml), profile.roleArn);
	const keys = await assumeRole(profile, role, saml);
	const until = new Date(keys.expiration).toLocaleString();
	process.stderr.write(`Signed in to ${role.roleArn} until ${until}\n`);
	return 0;
}

async function main(): Promise<number> {
	let args: ReturnType<typeof parse>;
	try {
		args = parse();
	} catch (error) {
		return usageError((error as Error).message);
	}
	const { values, positionals } = args;
	if (values.version) {
		process.stdout.write(`${version()}\n`);
		return 0;
	}
	const [command] = positionals;
	if (values.help || command === undefined) {
		process.stdout.write(USAGE);
		return 0;
	}
	if (command === "login") {
		return login(
			values.profile ?? (process.env.AWS_PROFILE || "default"),
			values.headless ?? false,
		);
	}
	return usageError(`Unknown command: ${command}`);
}

try {
	process.exitCode = await main();
} catch (error) {
	if (!(error instanceof UserError)) throw error;
	process.stderr.write(`${error.message}\n`);
	process.exitCode = 1;
}
