import assert from "node:assert/strict";
import childProcess, { spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { syncBuiltinESMExports } from "node:module";
import { homedir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { UserError } from "../src/errors.ts";
import { getSecret, setSecret } from "../src/store.ts";

const account = `entraws-test-${randomUUID()}`;

after(() => {
	if (process.platform === "darwin") {
		const item = ["-s", "entraws", "-a", account];
		spawnSync("/usr/bin/security", ["delete-generic-password", ...item]);
	} else if (process.platform === "win32") {
		rmSync(join(homedir(), ".entraws", `${account}.dpapi`), { force: true });
	} else {
		const item = ["service", "entraws", "account", account];
		spawnSync("secret-tool", ["clear", ...item]);
	}
});

test("stores, overwrites and refuses values", async (t) => {
	assert.equal(await getSecret(account), undefined);
	await setSecret(account, "AKIA|a+b/c=|tok|2026-01-02T03:04:05.000Z|0f");
	assert.equal(
		await getSecret(account),
		"AKIA|a+b/c=|tok|2026-01-02T03:04:05.000Z|0f",
	);
	const long = "x".repeat(3900);
	await setSecret(account, long);
	const start = Date.now();
	assert.equal(await getSecret(account), long);
	t.diagnostic(`one read took ${Date.now() - start} ms`);
	for (const bad of ['a"b', "a b", "a\nb", "a\\b", "é", ""]) {
		await assert.rejects(setSecret(account, bad), UserError);
	}
	if (process.platform !== "win32") {
		await assert.rejects(setSecret(account, "x".repeat(8192)), /too long/);
	}
	assert.equal(await getSecret(account), long);
});

test("gives up when the store does not answer in time", async () => {
	const unread = `${account}-unread`;
	const folder = join(homedir(), ".entraws");
	const file = join(folder, `${unread}.dpapi`);
	if (process.platform === "win32") {
		mkdirSync(folder, { recursive: true });
		writeFileSync(file, "");
	}
	const { execFile } = childProcess;
	const silent = ["-e", "setInterval(() => {}, 60_000)"];
	childProcess.execFile = ((
		_file: string,
		_args: string[],
		options: object,
		callback: () => void,
	) =>
		execFile(
			process.execPath,
			silent,
			options,
			callback,
		)) as unknown as typeof execFile;
	syncBuiltinESMExports();
	try {
		await assert.rejects(getSecret(unread, 100), /is locked|did not answer/);
	} finally {
		childProcess.execFile = execFile;
		syncBuiltinESMExports();
		rmSync(file, { force: true });
	}
});
