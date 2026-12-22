import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { after, test } from "node:test";
import { UserError } from "../src/config.ts";
import { getSecret, setSecret } from "../src/store.ts";

const account = `entraws-test-${randomUUID()}`;

after(() => {
	spawnSync("/usr/bin/security", [
		"delete-generic-password",
		"-s",
		"entraws",
		"-a",
		account,
	]);
});

test("stores, overwrites and refuses values", async () => {
	assert.equal(await getSecret(account), undefined);
	await setSecret(account, "AKIA|a+b/c=|tok|2026-01-02T03:04:05.000Z|0f");
	assert.equal(
		await getSecret(account),
		"AKIA|a+b/c=|tok|2026-01-02T03:04:05.000Z|0f",
	);
	const long = "x".repeat(3900);
	await setSecret(account, long);
	assert.equal(await getSecret(account), long);
	for (const bad of ['a"b', "a b", "a\nb", "a\\b", "é", ""]) {
		await assert.rejects(setSecret(account, bad), UserError);
	}
	await assert.rejects(setSecret(account, "x".repeat(4096)), /too long/);
	assert.equal(await getSecret(account), long);
});

test("gives up when the Keychain does not answer in time", async () => {
	await assert.rejects(getSecret(account, 1), /Keychain is locked/);
});
