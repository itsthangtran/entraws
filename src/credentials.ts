import { createHash, randomUUID } from "node:crypto";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { Cancelled, type captureSaml, Timeout } from "./browser.ts";
import type { Profile } from "./config.ts";
import { UserError } from "./errors.ts";
import {
	clearFailure,
	LockTimeout,
	readFailure,
	recordFailure,
	withLock,
} from "./lock.ts";
import { buildLoginUrl, chooseRole, parseRoles } from "./saml.ts";
import type { getSecret, setSecret } from "./store.ts";
import type { assumeRole, Credentials } from "./sts.ts";

const WINDOW_MS = 300_000;
const HEADLESS_MS = 10_000;
const DEADLINE_MS = 50_000;
const POLL_MS = 500;
const MIN_SECURITY_MS = 1000;
const SECURITY_MS = 10_000;
// The first Windows PowerShell start can take over 10 s. Elsewhere, report a locked Keychain early.
const FIRST_SECURITY_MS = process.platform === "win32" ? 30_000 : SECURITY_MS;
const COOLDOWN_MS = 10 * 60_000;
const MIN_REMAINING_MS = 15 * 60_000;
const MIN_USABLE_MS = 60_000;

export const NO_FAILURE = "none";

export interface StoredKeys extends Credentials {
	fingerprint: string;
}

export interface SignInContext {
	dir: string;
	signal: AbortSignal;
	overSsh: boolean;
	captureSaml: typeof captureSaml;
	assumeRole: typeof assumeRole;
	getSecret: typeof getSecret;
	setSecret: typeof setSecret;
}

export interface SignedIn {
	roleArn: string;
	expiration: string;
}

export interface CredentialsContext {
	dir: string;
	getSecret: typeof getSecret;
	startWorker(afterFailureId: string): void;
	deadlineMs?: number;
}

export function fingerprint(profile: Profile): string {
	const { tenantId, appIdUri, roleArn = "", durationSeconds } = profile;
	return createHash("sha256")
		.update([tenantId, appIdUri, roleArn, durationSeconds].join("\n"))
		.digest("hex")
		.slice(0, 16);
}

export function isFresh(
	keys: StoredKeys,
	profile: Profile,
	now: number,
): boolean {
	const remaining = Date.parse(keys.expiration) - now;
	const needed = Math.min(MIN_REMAINING_MS, profile.durationSeconds * 500);
	return keys.fingerprint === fingerprint(profile) && remaining > needed;
}

function isUsable(keys: StoredKeys, profile: Profile): boolean {
	const remaining = Date.parse(keys.expiration) - Date.now();
	return keys.fingerprint === fingerprint(profile) && remaining > MIN_USABLE_MS;
}

export function encodeKeys(keys: StoredKeys): string {
	return [
		keys.accessKeyId,
		keys.secretAccessKey,
		keys.sessionToken,
		keys.expiration,
		keys.fingerprint,
	].join("|");
}

function decodeKeys(value: string): StoredKeys | undefined {
	const [accessKeyId, secretAccessKey, sessionToken, expiration, print] =
		value.split("|");
	if (
		!accessKeyId ||
		!secretAccessKey ||
		!sessionToken ||
		!expiration ||
		!print
	) {
		return undefined;
	}
	return {
		accessKeyId,
		secretAccessKey,
		sessionToken,
		expiration,
		fingerprint: print,
	};
}

async function readKeys(
	profile: Profile,
	read: typeof getSecret,
	timeoutMs = SECURITY_MS,
): Promise<StoredKeys | undefined> {
	const value = await read(profile.name, timeoutMs);
	return value === undefined ? undefined : decodeKeys(value);
}

function capture(
	profile: Profile,
	context: SignInContext,
	headless: boolean,
): Promise<string> {
	const requestId = randomUUID();
	return context.captureSaml({
		url: buildLoginUrl(profile, requestId, new Date()),
		requestId,
		headless,
		timeoutMs: headless ? HEADLESS_MS : WINDOW_MS,
		userDataDir: join(context.dir, "chrome"),
		signal: context.signal,
	});
}

async function storeKeys(
	profile: Profile,
	context: SignInContext,
	saml: string,
): Promise<SignedIn> {
	const role = chooseRole(parseRoles(saml), profile.roleArn);
	const keys = await context.assumeRole(profile, role, saml);
	context.signal.throwIfAborted();
	await context.setSecret(
		profile.name,
		encodeKeys({ ...keys, fingerprint: fingerprint(profile) }),
	);
	clearFailure(context.dir, profile.name);
	return { roleArn: role.roleArn, expiration: keys.expiration };
}

export function signIn(
	profile: Profile,
	context: SignInContext,
): Promise<SignedIn> {
	return withLock(context.dir, context.signal, async () => {
		try {
			const saml = await capture(profile, context, false);
			return await storeKeys(profile, context, saml);
		} catch (error) {
			// Stops a waiting worker from opening a second window.
			if (error instanceof Cancelled || error instanceof Timeout) {
				recordFailure(context.dir, profile.name, error.message, true);
			}
			throw error;
		}
	});
}

async function captureQuietlyFirst(
	profile: Profile,
	context: SignInContext,
): Promise<string> {
	try {
		return await capture(profile, context, true);
	} catch (error) {
		if (!(error instanceof Timeout || error instanceof Cancelled)) throw error;
	}
	if (context.overSsh) {
		throw new UserError(
			`Sign-in needs a browser window. On this computer's own screen, run: entraws login --profile ${profile.name}`,
		);
	}
	return capture(profile, context, false);
}

export async function renew(
	profile: Profile,
	context: SignInContext,
	afterFailureId: string,
): Promise<number> {
	const { dir, signal } = context;
	try {
		return await withLock(dir, signal, async () => {
			const keys = await readKeys(
				profile,
				context.getSecret,
				FIRST_SECURITY_MS,
			);
			if (keys && isFresh(keys, profile, Date.now())) return 0;
			const failure = readFailure(dir, profile.name);
			if (failure && failure.id !== afterFailureId) return 1;
			const saml = await captureQuietlyFirst(profile, context);
			await storeKeys(profile, context, saml);
			return 0;
		});
	} catch (error) {
		if (!(error instanceof LockTimeout)) {
			const message =
				error instanceof UserError
					? error.message
					: `Sign-in failed. Run: entraws login --profile ${profile.name}`;
			const cooldown = error instanceof Cancelled || error instanceof Timeout;
			recordFailure(dir, profile.name, message, cooldown);
		}
		return 1;
	}
}

function toProcessJson(keys: StoredKeys): string {
	return JSON.stringify({
		Version: 1,
		AccessKeyId: keys.accessKeyId,
		SecretAccessKey: keys.secretAccessKey,
		SessionToken: keys.sessionToken,
		Expiration: keys.expiration,
	});
}

export async function credentials(
	profile: Profile,
	context: CredentialsContext,
): Promise<string> {
	const deadline = Date.now() + (context.deadlineMs ?? DEADLINE_MS);
	const read = (limit = SECURITY_MS) =>
		readKeys(
			profile,
			context.getSecret,
			Math.max(MIN_SECURITY_MS, Math.min(limit, deadline - Date.now())),
		);

	const stored = await read(FIRST_SECURITY_MS);
	if (stored && isFresh(stored, profile, Date.now())) {
		return toProcessJson(stored);
	}
	try {
		return toProcessJson(await renewedKeys(profile, context, deadline, read));
	} catch (error) {
		if (stored && isUsable(stored, profile)) return toProcessJson(stored);
		throw error;
	}
}

async function renewedKeys(
	profile: Profile,
	context: CredentialsContext,
	deadline: number,
	read: () => Promise<StoredKeys | undefined>,
): Promise<StoredKeys> {
	const { dir } = context;
	const before = readFailure(dir, profile.name);
	if (before?.cooldown) {
		const age = Date.now() - before.at;
		if (age >= 0 && age < COOLDOWN_MS) {
			throw new UserError(
				`${before.message}\nRun: entraws login --profile ${profile.name}`,
			);
		}
	}

	context.startWorker(before?.id ?? NO_FAILURE);
	while (deadline - Date.now() > POLL_MS + MIN_SECURITY_MS) {
		await sleep(POLL_MS);
		const keys = await read();
		if (keys && isFresh(keys, profile, Date.now())) return keys;
		const failure = readFailure(dir, profile.name);
		if (failure && failure.id !== before?.id) {
			throw new UserError(failure.message);
		}
	}
	throw new UserError(
		"Finish signing in in the browser window, then run your command again.",
	);
}
