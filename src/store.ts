import { execFile } from "node:child_process";
import { UserError } from "./config.ts";

const SECURITY = "/usr/bin/security";
const SERVICE = "entraws";
const DEFAULT_TIMEOUT_MS = 10_000;
const MAX_LINE_BYTES = 4095;
const NOT_FOUND = 44;
const LOCKED = 36;

interface Result {
	code: number;
	stdout: string;
}

function lockedError(): UserError {
	return new UserError("The Keychain is locked. Run: security unlock-keychain");
}

function security(
	args: string[],
	input: string,
	timeoutMs: number,
): Promise<Result> {
	return new Promise((resolve, reject) => {
		const child = execFile(
			SECURITY,
			args,
			{ timeout: Math.max(1, timeoutMs), killSignal: "SIGKILL" },
			(error, stdout) => {
				if (!error) resolve({ code: 0, stdout });
				else if (error.killed) reject(lockedError());
				else if (typeof error.code === "number") {
					resolve({ code: error.code, stdout });
				} else reject(new UserError(`Cannot run ${SECURITY}.`));
			},
		);
		child.stdin?.on("error", () => {});
		child.stdin?.end(input);
	});
}

export async function getSecret(
	account: string,
	timeoutMs = DEFAULT_TIMEOUT_MS,
): Promise<string | undefined> {
	const { code, stdout } = await security(
		["find-generic-password", "-s", SERVICE, "-a", account, "-w"],
		"",
		timeoutMs,
	);
	if (code === 0) return stdout.trimEnd();
	if (code === NOT_FOUND) return undefined;
	if (code === LOCKED) throw lockedError();
	throw new UserError(`Cannot read the Keychain (security exit ${code}).`);
}

export async function setSecret(
	account: string,
	value: string,
	timeoutMs = DEFAULT_TIMEOUT_MS,
): Promise<void> {
	if (!/^[A-Za-z0-9+/=:._|-]+$/.test(value)) {
		throw new UserError("The AWS keys contain an unexpected character.");
	}
	const line = `add-generic-password -U -s ${SERVICE} -a "${account}" -w "${value}"\n`;
	if (Buffer.byteLength(line) > MAX_LINE_BYTES) {
		throw new UserError(
			"The AWS session token is too long for the macOS Keychain",
		);
	}
	await security(["-i"], line, timeoutMs);
	if ((await getSecret(account, timeoutMs)) !== value) {
		throw new UserError("Cannot save the AWS keys in the Keychain.");
	}
}
