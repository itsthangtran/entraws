import assert from "node:assert/strict";
import { once } from "node:events";
import http, { createServer, type Server } from "node:http";
import https from "node:https";
import type { AddressInfo } from "node:net";
import { text } from "node:stream/consumers";
import { after, before, type TestContext, test } from "node:test";
import { UserError } from "../src/errors.ts";
import { assumeRole } from "../src/sts.ts";

const profile = { region: "eu-west-1", durationSeconds: 7200 };
const role = {
	roleArn: "arn:aws:iam::123456789012:role/dev",
	principalArn: "arn:aws:iam::123456789012:saml-provider/entra",
};
const assertion = "PHNhbWw+a+b/c=";

let answer = { status: 200, body: "" };
let received:
	| { method?: string; accept?: string; type?: string; body: string }
	| undefined;
const server = createServer(async (request, reply) => {
	received = {
		method: request.method,
		accept: request.headers.accept,
		type: request.headers["content-type"],
		body: await text(request),
	};
	reply.statusCode = answer.status;
	reply.end(answer.body);
});

async function listen(target: Server): Promise<string> {
	await once(target.listen(0, "127.0.0.1"), "listening");
	return `http://127.0.0.1:${(target.address() as AddressInfo).port}/`;
}

let origin = "";
before(async () => {
	origin = await listen(server);
});
after(() => {
	server.close();
	server.closeAllConnections();
});

/** Sends the STS request to `target` and records the URL it was meant for. */
function redirect(t: TestContext, target = origin): string[] {
	const requested: string[] = [];
	t.mock.method(
		https,
		"request",
		(
			url: string,
			{ method, headers }: https.RequestOptions,
			listener: (response: http.IncomingMessage) => void,
		) => {
			requested.push(url);
			const agent = new http.Agent();
			return http.request(target, { method, headers, agent }, listener);
		},
	);
	return requested;
}

function reply(body: unknown, status = 200): void {
	answer = {
		status,
		body: typeof body === "string" ? body : JSON.stringify(body),
	};
}

const success = (Expiration: number | string) => ({
	AssumeRoleWithSAMLResponse: {
		AssumeRoleWithSAMLResult: {
			Credentials: {
				AccessKeyId: "id",
				SecretAccessKey: "secret",
				SessionToken: "token",
				Expiration,
			},
		},
	},
});

const failsWith = (message: string | RegExp) => (error: unknown) => {
	assert.ok(error instanceof UserError);
	if (typeof message === "string") assert.equal(error.message, message);
	else assert.match(error.message, message);
	return true;
};

test("posts the form to the regional STS host", async (t) => {
	const requested = redirect(t);
	reply(success(1_800_000_000));
	await assumeRole(profile, role, assertion);
	assert.deepEqual(requested, ["https://sts.eu-west-1.amazonaws.com/"]);
	assert.equal(received?.method, "POST");
	assert.equal(received.accept, "application/json");
	assert.match(received.type ?? "", /^application\/x-www-form-urlencoded\b/);
	assert.deepEqual(Object.fromEntries(new URLSearchParams(received.body)), {
		Action: "AssumeRoleWithSAML",
		Version: "2011-06-15",
		RoleArn: role.roleArn,
		PrincipalArn: role.principalArn,
		SAMLAssertion: assertion,
		DurationSeconds: "7200",
	});
});

test("returns the keys with an ISO expiration", async (t) => {
	redirect(t);
	for (const expiration of [1_800_000_000, "2027-01-15T08:00:00Z"]) {
		reply(success(expiration));
		assert.deepEqual(await assumeRole(profile, role, assertion), {
			accessKeyId: "id",
			secretAccessKey: "secret",
			sessionToken: "token",
			expiration: "2027-01-15T08:00:00.000Z",
		});
	}
});

test("reports an AWS error", async (t) => {
	redirect(t);
	reply({ Error: { Code: "AccessDenied", Message: "Not allowed." } }, 403);
	await assert.rejects(
		assumeRole(profile, role, assertion),
		failsWith("AWS STS: AccessDenied: Not allowed."),
	);
});

test("adds a hint when the duration is too long", async (t) => {
	redirect(t);
	const Message = "The requested DurationSeconds is too long.";
	reply({ Error: { Code: "ValidationError", Message } }, 400);
	await assert.rejects(
		assumeRole(profile, role, assertion),
		failsWith(
			`AWS STS: ValidationError: ${Message}\nLower azure_default_duration_hours for this profile.`,
		),
	);
});

test("reports the status of a reply that is not JSON", async (t) => {
	redirect(t);
	reply("<html>Bad gateway</html>", 502);
	await assert.rejects(
		assumeRole(profile, role, assertion),
		failsWith("sts.eu-west-1.amazonaws.com answered HTTP 502."),
	);
});

test("reports a refused connection", async (t) => {
	const closed = createServer();
	const target = await listen(closed);
	await new Promise((done) => closed.close(done));
	redirect(t, target);
	await assert.rejects(
		assumeRole(profile, role, assertion),
		failsWith(/^Cannot reach sts\..*: .*ECONNREFUSED/),
	);
});

test("keeps the proxy password that older Node versions quote out of the message", async (t) => {
	t.mock.method(https, "request", () => {
		throw Object.assign(
			new Error(
				"Failed to establish tunnel to sts.eu-west-1.amazonaws.com:443 via http://me:hunter2@proxy:8080: HTTP/1.1 407 Proxy Authentication Required",
			),
			{ code: "ERR_PROXY_TUNNEL" },
		);
	});
	await assert.rejects(
		assumeRole(profile, role, assertion),
		failsWith(
			"Cannot reach sts.eu-west-1.amazonaws.com: the proxy refused the connection with HTTP 407. Check your network or VPN.",
		),
	);
});
