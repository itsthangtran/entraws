import { deflateRawSync } from "node:zlib";
import type { Profile } from "./config.ts";
import { UserError } from "./errors.ts";

const ROLE_ATTRIBUTE = "https://aws.amazon.com/SAML/Attributes/Role";

export interface Role {
	roleArn: string;
	principalArn: string;
}

function escapeXml(value: string): string {
	return value
		.replaceAll("&", "&amp;")
		.replaceAll("<", "&lt;")
		.replaceAll(">", "&gt;")
		.replaceAll('"', "&quot;")
		.replaceAll("'", "&apos;");
}

export function buildLoginUrl(
	profile: Pick<Profile, "tenantId" | "appIdUri">,
	id: string,
	now: Date,
): string {
	const xml =
		`<samlp:AuthnRequest xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" ID="id${escapeXml(id)}" Version="2.0" IssueInstant="${now.toISOString()}" IsPassive="false" AssertionConsumerServiceURL="https://signin.aws.amazon.com/saml">` +
		`<Issuer xmlns="urn:oasis:names:tc:SAML:2.0:assertion">${escapeXml(profile.appIdUri)}</Issuer>` +
		`<samlp:NameIDPolicy Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress"/></samlp:AuthnRequest>`;
	const request = encodeURIComponent(deflateRawSync(xml).toString("base64"));
	return `https://login.microsoftonline.com/${profile.tenantId}/saml2?SAMLRequest=${request}`;
}

export function parseRoles(samlResponse: string): Role[] {
	const xml = Buffer.from(samlResponse, "base64").toString("utf8");
	const roles: Role[] = [];
	const attributes =
		/<(?:[\w.-]+:)?Attribute(\s[^>]*)>([\s\S]*?)<\/(?:[\w.-]+:)?Attribute\s*>/g;
	for (const [, head = "", body = ""] of xml.matchAll(attributes)) {
		if (/\sName\s*=\s*(["'])(.*?)\1/.exec(head)?.[2] !== ROLE_ATTRIBUTE) {
			continue;
		}
		const values = /<(?:[\w.-]+:)?AttributeValue(?:\s[^>]*)?>([^<]*)</g;
		for (const [, value = ""] of body.matchAll(values)) {
			const arns = value.split(",").map((arn) => arn.trim());
			const roleArn = arns.find((arn) => arn.includes(":role/"));
			const principalArn = arns.find((arn) => arn.includes(":saml-provider/"));
			if (roleArn && principalArn) roles.push({ roleArn, principalArn });
		}
	}
	return roles;
}

export function chooseRole(roles: Role[], configuredArn?: string): Role {
	const [first] = roles;
	if (!first) throw new UserError("Entra ID returned no AWS role");
	const list = roles.map((role) => `  ${role.roleArn}`).join("\n");
	if (configuredArn) {
		const match = roles.find((role) => role.roleArn === configuredArn);
		if (match) return match;
		throw new UserError(
			`Entra ID did not offer ${configuredArn}. Available roles:\n${list}`,
		);
	}
	if (roles.length === 1) return first;
	throw new UserError(
		`Entra ID offers several roles:\n${list}\nAdd one to the profile in your AWS config file:\nazure_default_role_arn = <arn>`,
	);
}
