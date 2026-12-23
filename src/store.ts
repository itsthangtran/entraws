import { execFile } from "node:child_process";
import { randomUUID } from "node:crypto";
import {
	mkdirSync,
	readFileSync,
	renameSync,
	rmSync,
	writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { UserError } from "./config.ts";

const SERVICE = "entraws";
const DEFAULT_TIMEOUT_MS = 10_000;

interface Result {
	code: number | string;
	stdout: string;
	stderr: string;
}

interface Store {
	get(account: string, timeoutMs: number): Promise<string | undefined>;
	set(account: string, value: string, timeoutMs: number): Promise<void>;
}

const TIMED_OUT = "timed out";

function run(
	file: string,
	args: string[],
	input: string,
	timeoutMs: number,
	env = process.env,
): Promise<Result> {
	return new Promise((resolve) => {
		const child = execFile(
			file,
			args,
			{
				timeout: Math.max(1, timeoutMs),
				killSignal: "SIGKILL",
				windowsHide: true,
				env,
			},
			(error, stdout, stderr) => {
				const code = error?.killed ? TIMED_OUT : (error?.code ?? "unknown");
				resolve({ code: error ? code : 0, stdout, stderr });
			},
		);
		child.stdin?.on("error", () => {});
		child.stdin?.end(input);
	});
}

const SECURITY = "/usr/bin/security";
const MAX_LINE_BYTES = 4095;
const NOT_FOUND = 44;
const LOCKED = 36;

async function security(
	args: string[],
	input: string,
	timeoutMs: number,
): Promise<Result> {
	const result = await run(SECURITY, args, input, timeoutMs);
	if (result.code === TIMED_OUT || result.code === LOCKED) {
		throw new UserError(
			"The Keychain is locked. Run: security unlock-keychain",
		);
	}
	if (typeof result.code === "string") {
		throw new UserError(`Cannot run ${SECURITY}.`);
	}
	return result;
}

const keychain: Store = {
	async get(account, timeoutMs) {
		const { code, stdout } = await security(
			["find-generic-password", "-s", SERVICE, "-a", account, "-w"],
			"",
			timeoutMs,
		);
		if (code === 0) return stdout.trimEnd();
		if (code === NOT_FOUND) return undefined;
		throw new UserError(`Cannot read the Keychain (security exit ${code}).`);
	},
	async set(account, value, timeoutMs) {
		const line = `add-generic-password -U -s ${SERVICE} -a "${account}" -w "${value}"\n`;
		if (Buffer.byteLength(line) > MAX_LINE_BYTES) {
			throw new UserError(
				"The AWS session token is too long for the macOS Keychain",
			);
		}
		await security(["-i"], line, timeoutMs);
	},
};

function dpapiFile(account: string): string {
	return join(homedir(), ".entraws", `${account}.dpapi`);
}

async function dpapi(
	method: "Protect" | "Unprotect",
	base64: string,
	timeoutMs: number,
): Promise<string> {
	const script = `$ErrorActionPreference='Stop'; Add-Type -AssemblyName System.Security; $b=[Convert]::FromBase64String([Console]::In.ReadToEnd()); [Convert]::ToBase64String([Security.Cryptography.ProtectedData]::${method}($b,$null,'CurrentUser'))`;
	// PowerShell 7 puts its own modules in PSModulePath, and Windows PowerShell cannot load them.
	const env = Object.fromEntries(
		Object.entries(process.env).filter(
			([name]) => !/^PSModulePath$/i.test(name),
		),
	);
	const { code, stdout, stderr } = await run(
		join(
			process.env.SystemRoot ?? "C:\\Windows",
			"System32\\WindowsPowerShell\\v1.0\\powershell.exe",
		),
		["-NoProfile", "-NonInteractive", "-Command", script],
		base64,
		timeoutMs,
		env,
	);
	if (code === 0) return stdout.trim();
	if (code === TIMED_OUT) {
		throw new UserError("Windows PowerShell did not answer in time.");
	}
	if (/ConstrainedLanguage|language mode/i.test(stderr)) {
		throw new UserError(
			"Company policy blocks the PowerShell features that entraws needs to encrypt the AWS keys.",
		);
	}
	throw new UserError(
		method === "Protect"
			? "Windows cannot encrypt the AWS keys."
			: "Windows cannot decrypt the saved AWS keys. Run entraws login again.",
	);
}

const dpapiFiles: Store = {
	async get(account, timeoutMs) {
		let encrypted: string;
		try {
			encrypted = readFileSync(dpapiFile(account), "utf8");
		} catch (error) {
			if ((error as NodeJS.ErrnoException).code === "ENOENT") return undefined;
			throw error;
		}
		const base64 = await dpapi("Unprotect", encrypted, timeoutMs);
		return Buffer.from(base64, "base64").toString("utf8");
	},
	async set(account, value, timeoutMs) {
		const base64 = Buffer.from(value).toString("base64");
		const encrypted = await dpapi("Protect", base64, timeoutMs);
		const path = dpapiFile(account);
		const temporary = `${path}.${randomUUID()}`;
		mkdirSync(join(homedir(), ".entraws"), { recursive: true, mode: 0o700 });
		try {
			writeFileSync(temporary, encrypted);
			renameSync(temporary, path);
		} catch (error) {
			rmSync(temporary, { force: true });
			throw error;
		}
	},
};

const MAX_SECRET_BYTES = 8192;

async function secretTool(
	args: string[],
	input: string,
	timeoutMs: number,
): Promise<Result> {
	const result = await run("secret-tool", args, input, timeoutMs);
	if (result.code === "ENOENT") {
		throw new UserError(
			"Install secret-tool first (package libsecret-tools on Debian and Ubuntu).",
		);
	}
	if (result.code === TIMED_OUT) {
		throw new UserError(
			"The keyring is locked or did not answer. Unlock it, then try again.",
		);
	}
	if (result.code !== 0 && result.stderr.trim()) {
		throw new UserError(`The keyring failed: ${result.stderr.trim()}`);
	}
	return result;
}

const secretService: Store = {
	async get(account, timeoutMs) {
		const { code, stdout } = await secretTool(
			["lookup", "service", SERVICE, "account", account],
			"",
			timeoutMs,
		);
		return code === 0 ? stdout.trimEnd() : undefined;
	},
	async set(account, value, timeoutMs) {
		if (Buffer.byteLength(value) >= MAX_SECRET_BYTES) {
			throw new UserError("The AWS session token is too long for the keyring");
		}
		await secretTool(
			["store", `--label=${SERVICE}`, "service", SERVICE, "account", account],
			value,
			timeoutMs,
		);
	},
};

function store(): Store {
	switch (process.platform) {
		case "darwin":
			return keychain;
		case "win32":
			return dpapiFiles;
		case "linux":
			return secretService;
		default:
			throw new UserError("entraws runs on macOS, Windows and Linux only.");
	}
}

export async function getSecret(
	account: string,
	timeoutMs = DEFAULT_TIMEOUT_MS,
): Promise<string | undefined> {
	return store().get(account, timeoutMs);
}

export async function setSecret(
	account: string,
	value: string,
	timeoutMs = DEFAULT_TIMEOUT_MS,
): Promise<void> {
	if (!/^[A-Za-z0-9+/=:._|-]+$/.test(value)) {
		throw new UserError("The AWS keys contain an unexpected character.");
	}
	await store().set(account, value, timeoutMs);
	if ((await getSecret(account, timeoutMs)) !== value) {
		throw new UserError("Cannot save the AWS keys.");
	}
}
