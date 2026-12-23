import { randomUUID } from "node:crypto";
import { mkdirSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { UserError } from "./errors.ts";
import { hasCode, writeAtomically } from "./files.ts";

const RETRY_MS = 250;
// Longer than one renewal with two browser starts and a full sign-in window.
const WAIT_MS = 540_000;
const SQLITE_BUSY = 5;

export class LockTimeout extends UserError {
	override name = "LockTimeout";
}

export interface Failure {
	id: string;
	at: number;
	message: string;
	cooldown: boolean;
}

export async function withLock<T>(
	dir: string,
	signal: AbortSignal,
	fn: () => Promise<T>,
): Promise<T> {
	// Loaded here so that reading fresh keys never pays for SQLite.
	const { DatabaseSync } = await import("node:sqlite");
	mkdirSync(dir, { recursive: true, mode: 0o700 });
	const db = new DatabaseSync(join(dir, "lock.db"), { timeout: 0 });
	try {
		const deadline = Date.now() + WAIT_MS;
		while (true) {
			signal.throwIfAborted();
			try {
				db.exec("BEGIN EXCLUSIVE");
				break;
			} catch (error) {
				if ((error as { errcode?: number }).errcode !== SQLITE_BUSY) {
					throw error;
				}
			}
			if (Date.now() >= deadline) {
				throw new LockTimeout("Another sign-in is still running");
			}
			await sleep(RETRY_MS, undefined, { signal }).catch(() =>
				signal.throwIfAborted(),
			);
		}
		try {
			return await fn();
		} finally {
			db.exec("COMMIT");
		}
	} finally {
		db.close();
	}
}

function failurePath(dir: string, profile: string): string {
	return join(dir, `failure-${profile}.json`);
}

export function readFailure(dir: string, profile: string): Failure | undefined {
	try {
		return JSON.parse(readFileSync(failurePath(dir, profile), "utf8"));
	} catch (error) {
		if (hasCode(error, "ENOENT")) return undefined;
		throw error;
	}
}

export function recordFailure(
	dir: string,
	profile: string,
	message: string,
	cooldown: boolean,
): void {
	const failure: Failure = {
		id: randomUUID(),
		at: Date.now(),
		message,
		cooldown,
	};
	mkdirSync(dir, { recursive: true, mode: 0o700 });
	writeAtomically(failurePath(dir, profile), JSON.stringify(failure), 0o600);
}

export function clearFailure(dir: string, profile: string): void {
	rmSync(failurePath(dir, profile), { force: true });
}
