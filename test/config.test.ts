import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { readProfile } from "../src/config.ts";
import { UserError } from "../src/errors.ts";

const TENANT = "00000000-0000-0000-0000-000000000000";
const dir = mkdtempSync(join(tmpdir(), "entraws-config-"));
const file = join(dir, "config");
after(() => rmSync(dir, { recursive: true }));

function read(name: string, text: string) {
	writeFileSync(file, text);
	return readProfile(name, { AWS_CONFIG_FILE: file });
}

function stage(...lines: string[]): string {
	return [
		"[profile stage]",
		`azure_tenant_id=${TENANT}`,
		"azure_app_id_uri=https://example.com/saml",
		...lines,
	].join("\n");
}

function rejects(name: string, text: string, message: RegExp) {
	assert.throws(
		() => read(name, text),
		(error) => error instanceof UserError && message.test(error.message),
	);
}

test("reads the default profile and fills in defaults", () => {
	const text = `[default]\nazure_tenant_id = example.com\nazure_app_id_uri = https://example.com/saml\\#x\n`;
	assert.deepEqual(read("default", text), {
		name: "default",
		tenantId: "example.com",
		appIdUri: "https://example.com/saml#x",
		durationSeconds: 3600,
		region: "us-east-1",
	});
});

test("reads a named profile among others", () => {
	const role = "arn:aws:iam::123456789012:role/team/dev";
	const text = `[default]\nregion = eu-west-1\n\n${stage(
		"# comment = x",
		"; comment = x",
		"  region = nested",
		`azure_default_role_arn = ${role}`,
		"azure_default_duration_hours=0.5",
		"region=ap-southeast-1",
	)}\n[profile prod]\nregion = us-west-2\n`;
	assert.deepEqual(read("stage", text), {
		name: "stage",
		tenantId: TENANT,
		appIdUri: "https://example.com/saml",
		roleArn: role,
		durationSeconds: 1800,
		region: "ap-southeast-1",
	});
});

test("accepts the duration text 1", () => {
	const profile = read("stage", stage("azure_default_duration_hours=1"));
	assert.equal(profile.durationSeconds, 3600);
});

test("rejects bad profiles", () => {
	rejects("prod", stage(), /Profile prod is not in/);
	rejects(
		"stage",
		`[profile stage]\nazure_tenant_id=${TENANT}`,
		/azure_app_id_uri is missing .*config/,
	);
	rejects(
		"stage",
		stage().replace(TENANT, "example.com/evil"),
		/azure_tenant_id/,
	);
	rejects(
		"stage",
		stage("azure_default_role_arn=arn:aws:iam::12:role/x"),
		/azure_default_role_arn/,
	);
	rejects("stage", stage("azure_default_duration_hours=13"), /0\.25 to 12/);
	rejects("stage", stage("azure_default_duration_hours=one"), /0\.25 to 12/);
	rejects("stage", stage("region=cn-north-1"), /GovCloud and China/);
	rejects("stage", stage("region=us-gov-west-1"), /GovCloud and China/);
	rejects("stage", stage("region=evil.example/"), /not an AWS region/);
	rejects("x;id", stage(), /Invalid profile name/);
	rejects("my team", stage(), /Invalid profile name/);
});

test("reports a missing config file", () => {
	assert.throws(
		() => readProfile("stage", { AWS_CONFIG_FILE: join(dir, "none") }),
		UserError,
	);
});
