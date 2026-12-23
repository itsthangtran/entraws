import assert from "node:assert/strict";
import { test } from "node:test";
import { inflateRawSync } from "node:zlib";
import { UserError } from "../src/errors.ts";
import { buildLoginUrl, chooseRole, parseRoles } from "../src/saml.ts";

const TENANT = "00000000-0000-0000-0000-000000000000";
const PROVIDER = "arn:aws:iam::123456789012:saml-provider/entra";
const DEV = "arn:aws:iam::123456789012:role/dev";
const OPS = "arn:aws:iam::123456789012:role/ops";

const encode = (xml: string) => Buffer.from(xml).toString("base64");

test("builds a login URL that decodes to the request", () => {
	const url = new URL(
		buildLoginUrl(
			{ tenantId: TENANT, appIdUri: "https://example.com/?a=1&b=2" },
			"abc",
			new Date("2026-01-02T03:04:05.000Z"),
		),
	);
	assert.equal(
		url.origin + url.pathname,
		`https://login.microsoftonline.com/${TENANT}/saml2`,
	);
	const request = url.searchParams.get("SAMLRequest") ?? "";
	assert.equal(
		inflateRawSync(Buffer.from(request, "base64")).toString(),
		'<samlp:AuthnRequest xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" ID="idabc" Version="2.0" IssueInstant="2026-01-02T03:04:05.000Z" IsPassive="false" AssertionConsumerServiceURL="https://signin.aws.amazon.com/saml"><Issuer xmlns="urn:oasis:names:tc:SAML:2.0:assertion">https://example.com/?a=1&amp;b=2</Issuer><samlp:NameIDPolicy Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress"/></samlp:AuthnRequest>',
	);
});

test("reads roles from an unprefixed document, in either ARN order", () => {
	const xml = `<AttributeStatement><Attribute Name="https://aws.amazon.com/SAML/Attributes/RoleSessionName"><AttributeValue>me</AttributeValue></Attribute><Attribute Name="https://aws.amazon.com/SAML/Attributes/Role"><AttributeValue>${DEV},${PROVIDER}</AttributeValue><AttributeValue> ${PROVIDER} , ${OPS} </AttributeValue></Attribute></AttributeStatement>`;
	assert.deepEqual(parseRoles(encode(xml)), [
		{ roleArn: DEV, principalArn: PROVIDER },
		{ roleArn: OPS, principalArn: PROVIDER },
	]);
});

test("reads roles from a prefixed document, in any attribute order", () => {
	const xml = `<saml:Attribute FriendlyName="Role" NameFormat='uri' Name='https://aws.amazon.com/SAML/Attributes/Role'>\n<saml:AttributeValue xsi:type="xs:string">${DEV},${PROVIDER}</saml:AttributeValue>\n</saml:Attribute>`;
	assert.deepEqual(parseRoles(encode(xml)), [
		{ roleArn: DEV, principalArn: PROVIDER },
	]);
});

test("chooses a role", () => {
	const dev = { roleArn: DEV, principalArn: PROVIDER };
	const ops = { roleArn: OPS, principalArn: PROVIDER };
	const rejects = (run: () => unknown, ...parts: string[]) =>
		assert.throws(run, (error) => {
			assert.ok(error instanceof UserError);
			for (const part of parts) assert.ok(error.message.includes(part));
			return true;
		});
	assert.equal(chooseRole([dev, ops], OPS), ops);
	assert.equal(chooseRole([dev]), dev);
	rejects(() => chooseRole([dev], OPS), DEV);
	rejects(
		() => chooseRole([dev, ops]),
		DEV,
		OPS,
		"azure_default_role_arn = <arn>",
	);
	rejects(() => chooseRole([], DEV), "Entra ID returned no AWS role");
});
