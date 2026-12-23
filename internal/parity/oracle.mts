// Answers one JSON request per line with what the TypeScript version does.
import { createInterface } from "node:readline";
import { readProfile } from "../../src/config.ts";
import { encodeKeys, fingerprint } from "../../src/credentials.ts";
import { chooseRole, parseRoles } from "../../src/saml.ts";
import { getSecret, setSecret } from "../../src/store.ts";

const operations: Record<string, (...args: never[]) => unknown> = {
	readProfile: (name: string, file: string) =>
		readProfile(name, { AWS_CONFIG_FILE: file }),
	fingerprint,
	encodeKeys,
	parseRoles,
	chooseRole,
	getSecret,
	setSecret,
};

for await (const line of createInterface({ input: process.stdin })) {
	const { operation, args } = JSON.parse(line);
	let answer: object;
	try {
		const run = operations[operation] as (...args: unknown[]) => unknown;
		answer = { value: (await run(...args)) ?? null };
	} catch (error) {
		answer = { error: (error as Error).message };
	}
	process.stdout.write(`${JSON.stringify(answer)}\n`);
}
