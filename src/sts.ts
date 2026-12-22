import { type Profile, UserError } from "./config.ts";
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

async function post(host: string, form: URLSearchParams): Promise<StsReply> {
	let response: Response;
	try {
		response = await fetch(`https://${host}/`, {
			method: "POST",
			headers: { Accept: "application/json" },
			body: form,
			signal: AbortSignal.timeout(15000),
		});
	} catch {
		throw new UserError(`Cannot reach ${host}. Check your network or VPN.`);
	}
	try {
		return (await response.json()) as StsReply;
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
