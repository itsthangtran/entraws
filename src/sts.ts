import https from "node:https";
import type { Duplex } from "node:stream";
import { text } from "node:stream/consumers";
import tls from "node:tls";
import type { Profile } from "./config.ts";
import { UserError } from "./errors.ts";
import type { Role } from "./saml.ts";

export interface Credentials {
	accessKeyId: string;
	secretAccessKey: string;
	sessionToken: string;
	expiration: string;
}

interface StsReply {
	Error?: { Code?: string; Message?: string };
	AssumeRoleWithSAMLResponse?: {
		AssumeRoleWithSAMLResult?: {
			Credentials?: {
				AccessKeyId: string;
				SecretAccessKey: string;
				SessionToken: string;
				Expiration: number | string;
			};
		};
	};
}

const TIMEOUT_MS = 15_000;

interface HttpReply {
	status: number;
	text: string;
}

async function send(host: string, body: string): Promise<HttpReply> {
	// @types/node 22 does not list proxyEnv.
	const options: https.AgentOptions & { proxyEnv: NodeJS.ProcessEnv } = {
		proxyEnv: process.env,
	};
	const agent = new https.Agent(options);
	// Behind a proxy, destroying the request leaves a socket that still waits for the tunnel.
	let socket: Duplex | null | undefined;
	const connect = agent.createConnection.bind(agent);
	agent.createConnection = (...args) => {
		socket = connect(...args);
		return socket;
	};
	const ca =
		process.env.NODE_USE_SYSTEM_CA === "0"
			? undefined
			: [
					...tls.getCACertificates("default"),
					...tls.getCACertificates("system"),
				];
	const { promise, resolve, reject } = Promise.withResolvers<HttpReply>();
	const request = https.request(
		`https://${host}/`,
		{
			method: "POST",
			agent,
			ca,
			headers: {
				Accept: "application/json",
				"Content-Type": "application/x-www-form-urlencoded;charset=UTF-8",
				"Content-Length": Buffer.byteLength(body),
			},
		},
		(response) => {
			text(response).then(
				(data) => resolve({ status: response.statusCode ?? 0, text: data }),
				reject,
			);
		},
	);
	const timer = setTimeout(() => {
		reject(new Error(`no answer within ${TIMEOUT_MS / 1000} seconds`));
		request.destroy();
	}, TIMEOUT_MS);
	request.on("error", reject);
	request.end(body);
	try {
		return await promise;
	} finally {
		clearTimeout(timer);
		socket?.destroy();
	}
}

function cause(error: unknown): string {
	const { message, code, name } = error as NodeJS.ErrnoException;
	// Node's own messages for proxy errors can quote the proxy password.
	if (code === "ERR_PROXY_TUNNEL") {
		const status = /HTTP\/1\.[01] (\d{3})[^\r\n]*$/.exec(message)?.[1];
		return `the proxy refused the connection${status ? ` with HTTP ${status}` : ""}`;
	}
	if (
		code === "ERR_PROXY_INVALID_CONFIG" ||
		code === "ERR_INVALID_URL" ||
		error instanceof URIError
	) {
		return "the proxy address is not valid";
	}
	return message.trim() || code || name;
}

async function post(host: string, form: URLSearchParams): Promise<StsReply> {
	let response: HttpReply;
	try {
		response = await send(host, form.toString());
	} catch (error) {
		throw new UserError(
			`Cannot reach ${host}: ${cause(error)}. Check your network or VPN.`,
		);
	}
	try {
		return JSON.parse(response.text) as StsReply;
	} catch {
		throw new UserError(`${host} answered HTTP ${response.status}.`);
	}
}

export async function assumeRole(
	profile: Pick<Profile, "region" | "durationSeconds">,
	role: Role,
	assertion: string,
): Promise<Credentials> {
	const reply = await post(
		`sts.${profile.region}.amazonaws.com`,
		new URLSearchParams({
			Action: "AssumeRoleWithSAML",
			Version: "2011-06-15",
			RoleArn: role.roleArn,
			PrincipalArn: role.principalArn,
			SAMLAssertion: assertion,
			DurationSeconds: String(profile.durationSeconds),
		}),
	);
	const keys =
		reply.AssumeRoleWithSAMLResponse?.AssumeRoleWithSAMLResult?.Credentials;
	if (!keys) {
		const { Code = "UnknownError", Message = "" } = reply.Error ?? {};
		const hint = Message.includes("DurationSeconds")
			? "\nLower azure_default_duration_hours for this profile."
			: "";
		throw new UserError(`AWS STS: ${Code}: ${Message}${hint}`);
	}
	const { Expiration } = keys;
	return {
		accessKeyId: keys.AccessKeyId,
		secretAccessKey: keys.SecretAccessKey,
		sessionToken: keys.SessionToken,
		expiration: new Date(
			typeof Expiration === "number" ? Expiration * 1000 : Expiration,
		).toISOString(),
	};
}
