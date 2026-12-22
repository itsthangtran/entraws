#!/usr/bin/env -S node --disable-warning=ExperimentalWarning
import { readFileSync } from "node:fs";
import { parseArgs } from "node:util";

const USAGE = `Usage: entraws <command> [options]

Options:
  --version   Print the version
  --help      Print this help
`;

function version(): string {
	const file = new URL("../package.json", import.meta.url);
	return JSON.parse(readFileSync(file, "utf8")).version;
}

function usageError(message: string): number {
	process.stderr.write(`${message}\n\n${USAGE}`);
	return 2;
}

function parse() {
	return parseArgs({
		allowPositionals: true,
		options: {
			help: { type: "boolean" },
			version: { type: "boolean" },
		},
	});
}

async function main(): Promise<number> {
	let args: ReturnType<typeof parse>;
	try {
		args = parse();
	} catch (error) {
		return usageError((error as Error).message);
	}
	const { values, positionals } = args;
	if (values.version) {
		process.stdout.write(`${version()}\n`);
		return 0;
	}
	const [command] = positionals;
	if (values.help || command === undefined) {
		process.stdout.write(USAGE);
		return 0;
	}
	return usageError(`Unknown command: ${command}`);
}

process.exitCode = await main();
