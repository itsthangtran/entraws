#!/usr/bin/env -S node --disable-warning=ExperimentalWarning
import { spawn } from "node:child_process";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { captureSaml } from "./browser.ts";
import {
	configPath,
	credentialsPath,
	type Profile,
	readProfile,
} from "./config.ts";
import {
	credentials,
	NO_FAILURE,
	renew,
	type SignInContext,
	signIn,
} from "./credentials.ts";
import { UserError } from "./errors.ts";
import { setup } from "./setup.ts";
import { getSecret, setSecret } from "./store.ts";
import { assumeRole } from "./sts.ts";

const USAGE = `Usage: entraws <command> [options]

Commands:
  login         Sign in through your browser
  credentials   Print AWS keys for credential_process
  setup         Switch aws-azure-login profiles to entraws

Options:
  --profile   AWS profile name (default: AWS_PROFILE, then "default")
  --dry-run   With setup: show the changes, write nothing
  --version   Print the version
  --help      Print this help
`;

class Interrupted extends Error {}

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
			after: { type: "string" },
			auto: { type: "boolean" },
			"dry-run": { type: "boolean" },
			help: { type: "boolean" },
			profile: { type: "string" },
			version: { type: "boolean" },
		},
	});
}

function stateDir(): string {
	return join(homedir(), ".entraws");
}

function signInContext(): SignInContext {
	const interrupt = new AbortController();
	for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"] as const) {
		process.on(signal, () => interrupt.abort(new Interrupted()));
	}
	return {
		dir: stateDir(),
		signal: interrupt.signal,
		overSsh: Boolean(process.env.SSH_CONNECTION),
		captureSaml,
		assumeRole,
		getSecret,
		setSecret,
	};
}

async function login(profile: Profile): Promise<number> {
	const { roleArn, expiration } = await signIn(profile, signInContext());
	const until = new Date(expiration).toLocaleString();
	process.stderr.write(`Signed in to ${roleArn} until ${until}\n`);
	return 0;
}

function startWorker(profile: Profile, afterFailureId: string): void {
	spawn(
		process.execPath,
		[
			"--disable-warning=ExperimentalWarning",
			fileURLToPath(import.meta.url),
			"login",
			"--auto",
			"--after",
			afterFailureId,
			"--profile",
			profile.name,
		],
		{ detached: true, stdio: "ignore", windowsHide: true },
	).unref();
}

async function printCredentials(profile: Profile): Promise<number> {
	const json = await credentials(profile, {
		dir: stateDir(),
		getSecret,
		startWorker: (afterFailureId) => startWorker(profile, afterFailureId),
	});
	process.stdout.write(`${json}\n`);
	return 0;
}

function runSetup(dryRun: boolean): number {
	const report = setup({
		home: homedir(),
		nodePath: realpathSync(process.execPath),
		cliPath: realpathSync(fileURLToPath(import.meta.url)),
		configFile: configPath(process.env),
		credentialsFile: credentialsPath(process.env),
		dryRun,
	});
	process.stdout.write(`${report.join("\n")}\n`);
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
	const [command, extra] = positionals;
	if (values.help || command === undefined) {
		process.stdout.write(USAGE);
		return 0;
	}
	if (extra !== undefined) return usageError(`Unexpected argument: ${extra}`);
	const profile = () =>
		readProfile(
			values.profile ?? (process.env.AWS_PROFILE || "default"),
			process.env,
		);
	if (command === "login") {
		return values.auto
			? renew(profile(), signInContext(), values.after ?? NO_FAILURE)
			: login(profile());
	}
	if (command === "setup") return runSetup(values["dry-run"] ?? false);
	if (command === "credentials") return printCredentials(profile());
	return usageError(`Unknown command: ${command}`);
}

try {
	process.exitCode = await main();
} catch (error) {
	if (error instanceof Interrupted) {
		process.exitCode = 130;
	} else if (error instanceof UserError) {
		process.stderr.write(`${error.message}\n`);
		process.exitCode = 1;
	} else throw error;
}
