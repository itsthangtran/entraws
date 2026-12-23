import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, beforeEach, test } from "node:test";
import { Cancelled, type CaptureOptions, Timeout } from "../src/browser.ts";
import type { Profile } from "../src/config.ts";
import {
	credentials,
	encodeKeys,
	fingerprint,
	isFresh,
	renew,
	type SignInContext,
	signIn,
} from "../src/credentials.ts";
import { UserError } from "../src/errors.ts";
import { clearFailure, readFailure, recordFailure } from "../src/lock.ts";

const ROLE = "arn:aws:iam::123456789012:role/dev";
const PROVIDER = "arn:aws:iam::123456789012:saml-provider/entra";
const SAML = Buffer.from(
	`<Attribute Name="https://aws.amazon.com/SAML/Attributes/Role"><AttributeValue>${ROLE},${PROVIDER}</AttributeValue></Attribute>`,
).toString("base64");

const profile: Profile = {
	name: "stage",
	tenantId: "00000000-0000-0000-0000-000000000000",
	appIdUri: "https://example.com/saml",
	roleArn: ROLE,
	durationSeconds: 3600,
	region: "us-east-1",
};
const minutes = (count: number) =>
	new Date(Date.now() + count * 60_000).toISOString();
const keys = (expiration: string, of = profile) => ({
	accessKeyId: "ASIAEXAMPLE",
	secretAccessKey: "secret",
	sessionToken: "token",
	expiration,
	fingerprint: fingerprint(of),
});

const dir = mkdtempSync(join(tmpdir(), "entraws-credentials-"));
after(() => rmSync(dir, { recursive: true, force: true }));

let stored: string | undefined;
let captures: boolean[];
beforeEach(() => {
	stored = undefined;
	captures = [];
	clearFailure(dir, "stage");
});

const getSecret = async () => stored;

function context(
	capture: (options: CaptureOptions) => string = () => SAML,
	overrides: Partial<SignInContext> = {},
): SignInContext {
	return {
		dir,
		signal: new AbortController().signal,
		overSsh: false,
		captureSaml: async (options) => {
			captures.push(options.headless);
			return capture(options);
		},
		assumeRole: async () => keys(minutes(60)),
		getSecret,
		setSecret: async (_account, value) => {
			stored = value;
		},
		...overrides,
	};
}

const failHeadless = (error: Error) => (options: CaptureOptions) => {
	if (options.headless) throw error;
	return SAML;
};

function get(startWorker: (after: string) => void, deadlineMs = 5000) {
	return credentials(profile, { dir, getSecret, startWorker, deadlineMs });
}

const noWorker = () => assert.fail("a worker was started");

test("judges freshness by time left and fingerprint", () => {
	const now = Date.now();
	const short = { ...profile, durationSeconds: 900 };
	assert.ok(isFresh(keys(minutes(14), short), short, now));
	assert.ok(!isFresh(keys(minutes(7), short), short, now));
	assert.ok(isFresh(keys(minutes(16)), profile, now));
	assert.ok(!isFresh(keys(minutes(14)), profile, now));
	const other = { ...profile, roleArn: `${ROLE}-other` };
	assert.ok(!isFresh(keys(minutes(60)), other, now));
});

test("prints fresh stored keys without a worker", async () => {
	const expiration = minutes(60);
	stored = encodeKeys(keys(expiration));
	assert.deepEqual(JSON.parse(await get(noWorker)), {
		Version: 1,
		AccessKeyId: "ASIAEXAMPLE",
		SecretAccessKey: "secret",
		SessionToken: "token",
		Expiration: expiration,
	});
});

test("waits for the worker's keys", async () => {
	stored = "damaged";
	const json = await get((after) => {
		assert.equal(after, "none");
		setTimeout(() => {
			stored = encodeKeys(keys(minutes(60)));
		}, 700);
	});
	assert.equal(JSON.parse(json).AccessKeyId, "ASIAEXAMPLE");
});

test("reports a new failure and ignores the old one", async () => {
	recordFailure(dir, "stage", "old problem", false);
	const old = readFailure(dir, "stage");
	const run = get((after) => {
		assert.equal(after, old?.id);
		setTimeout(() => recordFailure(dir, "stage", "new problem", false), 700);
	});
	await assert.rejects(run, (error: Error) => {
		assert.ok(error instanceof UserError);
		return error.message === "new problem";
	});
});

test("asks the user to finish when time runs out", async () => {
	await assert.rejects(
		get(() => {}, 2200),
		/Finish signing in/,
	);
});

test("always gives the Keychain at least a second to answer", async () => {
	const timeouts: (number | undefined)[] = [];
	const run = credentials(profile, {
		dir,
		getSecret: async (_account, timeoutMs) => {
			timeouts.push(timeoutMs);
			return undefined;
		},
		startWorker: () => {},
		deadlineMs: 2600,
	});
	await assert.rejects(run, /Finish signing in/);
	assert.ok(timeouts.length > 1);
	assert.ok(timeouts.every((timeout) => timeout && timeout >= 1000));
});

const firstReadMs = process.platform === "win32" ? 30_000 : 10_000;

test("gives the first read longer on Windows only, and polls for 10 s", async () => {
	const timeouts: (number | undefined)[] = [];
	await credentials(profile, {
		dir,
		getSecret: async (_account, timeoutMs) => {
			timeouts.push(timeoutMs);
			return timeouts.length > 1 ? encodeKeys(keys(minutes(60))) : undefined;
		},
		startWorker: () => {},
	});
	assert.deepEqual(timeouts, [firstReadMs, 10_000]);
});

test("caps the first read by the time left", async () => {
	let timeout = 0;
	await credentials(profile, {
		dir,
		getSecret: async (_account, timeoutMs = 0) => {
			timeout = timeoutMs;
			return encodeKeys(keys(minutes(60)));
		},
		startWorker: noWorker,
		deadlineMs: 5000,
	});
	assert.ok(timeout >= 1000 && timeout <= 5000);
});

test("a worker waits longer for its read on Windows only", async () => {
	const timeouts: (number | undefined)[] = [];
	const used = context(undefined, {
		getSecret: async (_account, timeoutMs) => {
			timeouts.push(timeoutMs);
			return encodeKeys(keys(minutes(60)));
		},
	});
	assert.equal(await renew(profile, used, "none"), 0);
	assert.deepEqual(timeouts, [firstReadMs]);
});

test("cools down after the user closes the window", async () => {
	for (const message of ["Sign-in was cancelled.", "Any other text."]) {
		recordFailure(dir, "stage", message, true);
		await assert.rejects(get(noWorker), /entraws login --profile stage/);
	}
	recordFailure(dir, "stage", "Sign-in was cancelled.", false);
	let spawned = false;
	const uncooled = get(() => {
		spawned = true;
	}, 1600);
	await assert.rejects(uncooled, /Finish signing in/);
	assert.ok(spawned);
	for (const offset of [-11 * 60_000, 60_000]) {
		const at = Date.now() + offset;
		writeFileSync(
			join(dir, "failure-stage.json"),
			JSON.stringify({
				id: "x",
				at,
				message: "Sign-in timed out.",
				cooldown: true,
			}),
		);
		let started = false;
		const run = get(() => {
			started = true;
		}, 1600);
		await assert.rejects(run, /Finish signing in/);
		assert.ok(started);
	}
});

test("falls back to keys that still work when the renewal fails", async () => {
	const failNow = () =>
		recordFailure(dir, "stage", "Sign-in was cancelled.", true);
	const expiration = minutes(10);
	stored = encodeKeys(keys(expiration));
	assert.equal(JSON.parse(await get(failNow)).Expiration, expiration);
	assert.equal(JSON.parse(await get(noWorker)).Expiration, expiration);
	clearFailure(dir, "stage");
	assert.equal(JSON.parse(await get(() => {}, 2200)).Expiration, expiration);

	const other = { ...profile, roleArn: `${ROLE}-other` };
	for (const unusable of [keys(minutes(-1)), keys(expiration, other)]) {
		clearFailure(dir, "stage");
		stored = encodeKeys(unusable);
		await assert.rejects(get(failNow), /was cancelled/);
	}
});

test("renews without a window", async () => {
	recordFailure(dir, "stage", "old problem", false);
	const id = readFailure(dir, "stage")?.id ?? "";
	assert.equal(await renew(profile, context(), id), 0);
	assert.deepEqual(captures, [true]);
	assert.equal(readFailure(dir, "stage"), undefined);
	assert.ok(stored?.endsWith(fingerprint(profile)));
});

test("a login by hand records a cooldown only for a closed or timed out window", async () => {
	const failing = (error: Error) =>
		signIn(
			profile,
			context(() => {
				throw error;
			}),
		);
	for (const error of [new Cancelled("closed"), new Timeout("slow")]) {
		clearFailure(dir, "stage");
		await assert.rejects(failing(error), error);
		assert.equal(readFailure(dir, "stage")?.cooldown, true);
	}
	clearFailure(dir, "stage");
	await assert.rejects(failing(new UserError("Cannot reach")), UserError);
	assert.equal(readFailure(dir, "stage"), undefined);
});

test("a closed login window stops the worker that waits for it", async () => {
	const closed = context(() => {
		throw new Cancelled("Sign-in was cancelled.");
	});
	await assert.rejects(signIn(profile, closed), Cancelled);
	assert.equal(await renew(profile, context(), "none"), 1);
	assert.deepEqual(captures, [false]);
});

test("opens a window when the saved session is refused", async () => {
	for (const error of [new Timeout("slow"), new Cancelled("closed")]) {
		captures = [];
		stored = undefined;
		assert.equal(await renew(profile, context(failHeadless(error)), "none"), 0);
		assert.deepEqual(captures, [true, false]);
	}
});

test("a queued worker does not sign in again", async () => {
	stored = encodeKeys(keys(minutes(60)));
	assert.equal(await renew(profile, context(), "none"), 0);
	stored = undefined;
	recordFailure(dir, "stage", "new problem", false);
	assert.equal(await renew(profile, context(), "none"), 1);
	assert.deepEqual(captures, []);
	assert.equal(readFailure(dir, "stage")?.message, "new problem");
});

test("records why a renewal failed", async () => {
	const failed = async (
		used: SignInContext,
		message: RegExp,
		cooldown = false,
	) => {
		clearFailure(dir, "stage");
		captures = [];
		assert.equal(await renew(profile, used, "none"), 1);
		assert.match(readFailure(dir, "stage")?.message ?? "", message);
		assert.equal(readFailure(dir, "stage")?.cooldown, cooldown);
	};
	const always = (error: Error) => () => {
		throw error;
	};
	await failed(
		context(always(new UserError("Cannot reach"))),
		/^Cannot reach$/,
	);
	assert.deepEqual(captures, [true]);
	await failed(
		context(always(new Cancelled("Sign-in was cancelled."))),
		/^Sign-in was cancelled\.$/,
		true,
	);
	await failed(
		context(always(new Timeout("Sign-in timed out."))),
		/^Sign-in timed out\.$/,
		true,
	);
	await failed(
		context(always(new Error("raw secret"))),
		/^Sign-in failed\. Run: entraws login --profile stage$/,
	);
	await failed(
		context(failHeadless(new Timeout("slow")), { overSsh: true }),
		/needs a browser window/,
	);
	assert.deepEqual(captures, [true]);
	const interrupted = AbortSignal.abort(new Error("interrupted"));
	await failed(
		context(undefined, { signal: interrupted }),
		/^Sign-in failed\./,
	);
});

test("a login by hand always opens the window and stores the keys", async () => {
	stored = encodeKeys(keys(minutes(60)));
	recordFailure(dir, "stage", "Sign-in was cancelled.", true);
	const result = await signIn(profile, context());
	assert.equal(result.roleArn, ROLE);
	assert.deepEqual(captures, [false]);
	assert.equal(readFailure(dir, "stage"), undefined);
});
