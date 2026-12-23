import { randomUUID } from "node:crypto";
import { chmodSync, renameSync, rmSync, writeFileSync } from "node:fs";

const RENAME_TRIES = 10;
const RETRY_MS = 50;

export function hasCode(error: unknown, ...codes: string[]): boolean {
	return codes.includes((error as NodeJS.ErrnoException).code ?? "");
}

/** On Windows a reader or a virus scanner can block the target for a moment. */
function rename(from: string, to: string): void {
	for (let attempt = 1; ; attempt++) {
		try {
			renameSync(from, to);
			return;
		} catch (error) {
			const blocked =
				process.platform === "win32" &&
				hasCode(error, "EPERM", "EACCES", "EBUSY");
			if (!blocked || attempt === RENAME_TRIES) throw error;
			Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, RETRY_MS);
		}
	}
}

export function writeAtomically(
	path: string,
	text: string,
	mode: number,
): void {
	const temporary = `${path}.${randomUUID()}`;
	try {
		writeFileSync(temporary, text, { flag: "wx", mode });
		chmodSync(temporary, mode);
		rename(temporary, path);
	} catch (error) {
		rmSync(temporary, { force: true });
		throw error;
	}
}
