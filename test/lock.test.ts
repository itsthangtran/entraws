import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import {
	clearFailure,
	readFailure,
	recordFailure,
	withLock,
} from "../src/lock.ts";

const home = mkdtempSync(join(tmpdir(), "entraws-lock-"));
const dir = join(home, ".entraws");
const { signal } = new AbortController();
after(() => rmSync(home, { recursive: true, force: true }));

test("takes the lock after its holder is killed", async () => {
	const lock = new URL("../src/lock.ts", import.meta.url).href;
	const holder = spawn(
		process.execPath,
		[
			"--input-type=module",
			"-e",
			`import { withLock } from ${JSON.stringify(lock)};
			await withLock(${JSON.stringify(dir)}, new AbortController().signal, async () => {
				console.log("held");
				await new Promise((done) => setTimeout(done, 60000));
			});`,
		],
		{ stdio: ["ignore", "pipe", "ignore"] },
	);
	await once(holder.stdout, "data");
	const waiting = withLock(dir, signal, async () => Date.now());
	await sleep(400);
	const killedAt = Date.now();
	holder.kill("SIGKILL");
	const takenAt = await waiting;
	assert.ok(takenAt >= killedAt);
	assert.ok(takenAt - killedAt < 2000);
});

test("waits for a holder that finishes", async () => {
	const order: string[] = [];
	const first = withLock(dir, signal, async () => {
		await sleep(1000);
		order.push("first");
	});
	await sleep(100);
	await withLock(dir, signal, async () => order.push("second"));
	await first;
	assert.deepEqual(order, ["first", "second"]);
});

test("releases the lock when the work fails", async () => {
	const broken = withLock(dir, signal, async () => {
		throw new Error("broken");
	});
	await assert.rejects(broken, /broken/);
	assert.equal(await withLock(dir, signal, async () => 1), 1);
});

test("Ctrl+C ends a waiting login", async () => {
	mkdirSync(dir, { recursive: true });
	const config = join(home, "config");
	writeFileSync(
		config,
		"[profile t]\nazure_tenant_id=00000000-0000-0000-0000-000000000000\nazure_app_id_uri=https://example.com/saml\n",
	);
	await withLock(dir, signal, async () => {
		const cli = fileURLToPath(new URL("../src/cli.ts", import.meta.url));
		const waiter = spawn(process.execPath, [cli, "login", "--profile", "t"], {
			env: {
				...process.env,
				HOME: home,
				USERPROFILE: home,
				AWS_CONFIG_FILE: config,
			},
			stdio: "ignore",
		});
		const exited = once(waiter, "exit");
		// A slow CI machine needs seconds to start the CLI and install its handlers.
		await sleep(5000);
		assert.equal(waiter.exitCode, null);
		const start = Date.now();
		waiter.kill("SIGINT");
		// Windows cannot send Ctrl+C to one process, so there it is only killed.
		const expected =
			process.platform === "win32" ? [null, "SIGINT"] : [130, null];
		assert.deepEqual(await exited, expected);
		assert.ok(Date.now() - start < 1000);
	});
});

test("keeps the last failure of each profile", () => {
	recordFailure(dir, "stage", "one", false);
	const first = readFailure(dir, "stage");
	recordFailure(dir, "stage", "two", false);
	const second = readFailure(dir, "stage");
	assert.equal(second?.message, "two");
	assert.notEqual(second?.id, first?.id);
	assert.equal(readFailure(dir, "prod"), undefined);
	clearFailure(dir, "stage");
	clearFailure(dir, "stage");
	assert.equal(readFailure(dir, "stage"), undefined);
});
