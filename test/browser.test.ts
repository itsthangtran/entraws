import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { once } from "node:events";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import { after, before, test } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import {
	Cancelled,
	captureSaml,
	launch,
	Timeout,
	waitForSaml,
} from "../src/browser.ts";
import { UserError } from "../src/config.ts";

const AWS = "https://signin.aws.amazon.com/saml";
const requestId = "11111111-1111-4111-8111-111111111111";
const userDataDir = mkdtempSync(join(tmpdir(), "entraws-test-"));

const response = (id: string, padding = "") =>
	Buffer.from(`<Response InResponseTo="id${id}"/>${padding}`).toString(
		"base64",
	);
const form = (saml: string, target = "_self") =>
	`<form method="post" action="${AWS}" target="${target}"><input name="SAMLResponse" value="${saml}"></form>`;

const good = response(requestId);
const large = response(requestId, "x".repeat(200_000));
const pages: Record<string, string> = {
	"/good": `${form(good)}<script>document.forms[0].submit()</script>`,
	"/large": `${form(large)}<script>document.forms[0].submit()</script>`,
	"/hostile": `<iframe name="other"></iframe>${form(response("other"), "other")}${form(good)}<script>document.forms[0].submit();setTimeout(() => document.forms[1].submit(), 500)</script>`,
	"/idle": "waiting",
	"/password": `<form method="post" action="/good"><input name="passwd" value="hunter2"></form><script>document.forms[0].submit()</script>`,
};
const server = createServer((request, reply) => {
	if (request.url === "/held") return;
	reply.setHeader("content-type", "text/html");
	reply.end(pages[request.url ?? ""] ?? "");
});
let origin = "";

before(async () => {
	await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
	origin = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

after(async () => {
	server.close();
	server.closeAllConnections();
	rmSync(userDataDir, { recursive: true, force: true, maxRetries: 10 });
});

const capture = (url: string, timeoutMs = 20_000) =>
	captureSaml({
		url,
		requestId,
		headless: true,
		timeoutMs,
		userDataDir,
		signal: new AbortController().signal,
	});

async function assertNoBrowserLeft() {
	const [command, ...args] =
		process.platform === "win32"
			? [
					"powershell.exe",
					"-NoProfile",
					"-Command",
					`Get-CimInstance Win32_Process -Filter "Name='chrome.exe' or Name='msedge.exe'" | Where-Object CommandLine -like '*${basename(userDataDir)}*' | ForEach-Object ProcessId`,
				]
			: ["pgrep", "-f", userDataDir];
	const running = () => {
		const { error, stdout } = spawnSync(command, args, { encoding: "utf8" });
		assert.ifError(error);
		return stdout;
	};
	for (let i = 0; i < 20 && running(); i++) await sleep(100);
	assert.equal(running(), "");
}

test("returns the SAML response unchanged", async () => {
	assert.equal(await capture(`${origin}/good`), good);
	await assertNoBrowserLeft();
});

test("returns a large SAML response", async () => {
	assert.equal(await capture(`${origin}/large`), large);
});

test("ignores a response to another request", async () => {
	assert.equal(await capture(`${origin}/hostile`), good);
});

test("never receives a password typed in the browser", async () => {
	const { cdp, close } = launch(userDataDir, true);
	const events: string[] = [];
	cdp.on((event) => events.push(JSON.stringify(event)));
	try {
		const url = `${origin}/password`;
		const saml = await waitForSaml(cdp, { url, requestId, timeoutMs: 20_000 });
		assert.equal(saml, good);
		assert.ok(!events.some((event) => event.includes("hunter2")));
	} finally {
		await close();
	}
});

test("times out when nothing is submitted", async () => {
	const start = Date.now();
	await assert.rejects(capture(`${origin}/idle`, 1500), Timeout);
	assert.ok(Date.now() - start < 10_000);
	await assertNoBrowserLeft();
});

test("reports an unreachable host", async () => {
	await assert.rejects(
		capture("http://entraws.invalid/"),
		(error) => error instanceof UserError && /Cannot reach/.test(error.message),
	);
});

test("is cancelled when the window closes", async () => {
	const { cdp, close } = launch(userDataDir, true);
	try {
		const url = `${origin}/idle`;
		const waiting = waitForSaml(cdp, { url, requestId, timeoutMs: 20_000 });
		waiting.catch(() => {});
		let targetId: string | undefined;
		while (!targetId) {
			await sleep(50);
			const { targetInfos } = await cdp.send<{
				targetInfos: { targetId: string; url: string }[];
			}>("Target.getTargets");
			targetId = targetInfos.find((info) => info.url === url)?.targetId;
		}
		const start = Date.now();
		await cdp.send("Target.closeTarget", { targetId });
		await assert.rejects(waiting, Cancelled);
		assert.ok(Date.now() - start < 2000);
	} finally {
		await close();
	}
});

test("is cancelled when the window closes before the page loads", async () => {
	const { cdp, close } = launch(userDataDir, true);
	try {
		const arrived = once(server, "request");
		const url = `${origin}/held`;
		const waiting = waitForSaml(cdp, { url, requestId, timeoutMs: 20_000 });
		waiting.catch(() => {});
		await arrived;
		const { targetInfos } = await cdp.send<{
			targetInfos: { targetId: string; type: string }[];
		}>("Target.getTargets");
		const page = targetInfos.find((info) => info.type === "page");
		await cdp.send("Target.closeTarget", { targetId: page?.targetId });
		await assert.rejects(waiting, Cancelled);
	} finally {
		await close();
	}
});

test("reports a browser that cannot start", async () => {
	const path = join(userDataDir, "not-executable");
	writeFileSync(path, "", { mode: 0o600 });
	process.env.ENTRAWS_BROWSER = path;
	try {
		await assert.rejects(capture(`${origin}/idle`), (error) => {
			assert.ok(error instanceof UserError && !(error instanceof Cancelled));
			return /Cannot start the browser/.test(error.message);
		});
	} finally {
		delete process.env.ENTRAWS_BROWSER;
	}
});
