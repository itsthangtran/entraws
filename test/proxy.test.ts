import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import {
	after,
	afterEach,
	before,
	beforeEach,
	describe,
	test,
} from "node:test";
import { UserError } from "../src/config.ts";
import { assumeRole } from "../src/sts.ts";

const [major = 0, minor = 0] = process.versions.node.split(".").map(Number);
const supported =
	major > 24 || (major === 24 && minor >= 5) || (major === 22 && minor >= 21);

const VARIABLES = [
	"HTTPS_PROXY",
	"https_proxy",
	"HTTP_PROXY",
	"http_proxy",
	"NO_PROXY",
	"no_proxy",
];
const ASSERTION = "c2VjcmV0LXNhbWwtYXNzZXJ0aW9u";
const skip = supported ? false : "Node's proxy support needs 22.21 or 24.5";

describe("STS through a proxy", { skip }, () => {
	const connects: { target?: string; auth?: string }[] = [];
	let proxy: Server;
	let address: string;
	let saved: [string, string | undefined][];

	before(async () => {
		proxy = createServer().on("connect", (request, socket) => {
			connects.push({
				target: request.url,
				auth: request.headers["proxy-authorization"],
			});
			socket.end("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n");
		});
		proxy.listen(0, "127.0.0.1");
		await once(proxy, "listening");
		address = `127.0.0.1:${(proxy.address() as AddressInfo).port}`;
	});
	after(() => proxy.close());

	beforeEach(() => {
		saved = VARIABLES.map((name) => [name, process.env[name]]);
		for (const name of VARIABLES) delete process.env[name];
		connects.length = 0;
	});
	afterEach(() => {
		// Delete all first: Windows treats both spellings as one variable.
		for (const name of VARIABLES) delete process.env[name];
		for (const [name, value] of saved) {
			if (value !== undefined) process.env[name] = value;
		}
	});

	async function failure(): Promise<string> {
		let message = "";
		await assert.rejects(
			assumeRole(
				{ region: "eu-west-1", durationSeconds: 3600 },
				{
					roleArn: "arn:aws:iam::123456789012:role/dev",
					principalArn: "arn:aws:iam::123456789012:saml-provider/entra",
				},
				ASSERTION,
			),
			(error: Error) => {
				message = error.message;
				return error instanceof UserError;
			},
		);
		assert.ok(!message.includes(ASSERTION));
		return message;
	}

	test("tunnels to STS and names why the proxy refused", async () => {
		process.env.HTTPS_PROXY = `http://${address}`;
		const message = await failure();
		assert.deepEqual(connects, [
			{ target: "sts.eu-west-1.amazonaws.com:443", auth: undefined },
		]);
		assert.match(
			message,
			/^Cannot reach sts\.eu-west-1\.amazonaws\.com: the proxy refused the connection with HTTP 502\. Check your network or VPN\.$/,
		);
	});

	test("sends the proxy password to the proxy, not to the message", async () => {
		process.env.https_proxy = `http://proxyuser:hunter2%40x@${address}`;
		const message = await failure();
		const auth = Buffer.from("proxyuser:hunter2@x").toString("base64");
		assert.equal(connects[0]?.auth, `Basic ${auth}`);
		assert.doesNotMatch(message, /proxyuser|hunter2/);
	});

	test("hides the password of a proxy address it cannot read", async () => {
		for (const bad of ["hunter2@bad host", `hunter2%@${address}`]) {
			process.env.HTTPS_PROXY = `http://proxyuser:${bad}`;
			const message = await failure();
			assert.match(message, /proxy address is not valid/);
			assert.doesNotMatch(message, /proxyuser|hunter2/);
		}
	});
});
