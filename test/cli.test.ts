import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
	mkdtempSync,
	readdirSync,
	readFileSync,
	rmSync,
	statSync,
	writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";

const cli = fileURLToPath(new URL("../src/cli.ts", import.meta.url));
const home = mkdtempSync(join(tmpdir(), "entraws-cli-"));
const configFile = join(home, "my-config");
const credentialsFile = join(home, "my-credentials");
writeFileSync(configFile, "");

after(() => rmSync(home, { recursive: true, force: true, maxRetries: 10 }));

function run(args: string[], awsProfile?: string) {
	const env: NodeJS.ProcessEnv = {
		...process.env,
		HOME: home,
		USERPROFILE: home,
		AWS_CONFIG_FILE: configFile,
		AWS_SHARED_CREDENTIALS_FILE: credentialsFile,
		AWS_PROFILE: awsProfile,
	};
	if (awsProfile === undefined) delete env.AWS_PROFILE;
	const { error, status, stdout, stderr } = spawnSync(
		process.execPath,
		["--disable-warning=ExperimentalWarning", cli, ...args],
		{ env, encoding: "utf8", timeout: 60_000 },
	);
	assert.ifError(error);
	return { status, stdout, stderr };
}

test("prints usage for --help and for no command", () => {
	for (const args of [["--help"], []]) {
		const { status, stdout, stderr } = run(args);
		assert.equal(status, 0);
		assert.match(stdout, /^Usage: entraws <command>/);
		assert.equal(stderr, "");
	}
});

test("prints the package version", () => {
	const file = new URL("../package.json", import.meta.url);
	const { version } = JSON.parse(readFileSync(file, "utf8"));
	assert.deepEqual(run(["--version"]), {
		status: 0,
		stdout: `${version}\n`,
		stderr: "",
	});
});

test("rejects an unknown command or option with usage", () => {
	for (const arg of ["frobnicate", "--frobnicate"]) {
		const { status, stdout, stderr } = run([arg]);
		assert.equal(status, 2);
		assert.equal(stdout, "");
		assert.match(stderr, /frobnicate/);
		assert.match(stderr, /\n\nUsage: entraws <command>/);
	}
});

test("rejects an argument after the command", () => {
	for (const command of ["login", "credentials", "setup"]) {
		const { status, stdout, stderr } = run([command, "work"]);
		assert.equal(status, 2);
		assert.equal(stdout, "");
		assert.match(stderr, /^Unexpected argument: work\n\nUsage: entraws/);
	}
});

const missing = (name: string) => ({
	status: 1,
	stdout: "",
	stderr: `Profile ${name} is not in ${configFile}.\n`,
});

test("reports a missing profile in one line", () => {
	assert.deepEqual(
		run(["credentials", "--profile", "absent"]),
		missing("absent"),
	);
});

test("accepts the options of the background worker", () => {
	const worker = ["login", "--auto", "--after", "none", "--profile", "absent"];
	assert.deepEqual(run(worker), missing("absent"));
});

test("takes the profile from --profile, then AWS_PROFILE, then default", () => {
	assert.deepEqual(run(["credentials"]), missing("default"));
	assert.deepEqual(run(["credentials"], "from-env"), missing("from-env"));
	assert.deepEqual(
		run(["credentials", "--profile", "from-option"], "from-env"),
		missing("from-option"),
	);
});

function snapshot() {
	return readdirSync(home, { recursive: true, encoding: "utf8" })
		.sort()
		.map((name) => {
			const path = join(home, name);
			return [name, statSync(path).isFile() && readFileSync(path, "utf8")];
		});
}

test("setup --dry-run writes nothing", () => {
	writeFileSync(
		configFile,
		"[profile work]\nazure_tenant_id = example.com\nazure_app_id_uri = https://example.com/app\n",
	);
	writeFileSync(
		credentialsFile,
		"[work]\naws_access_key_id = id\naws_secret_access_key = secret\naws_session_token = token\n",
	);
	const before = snapshot();
	const { status, stdout, stderr } = run(["setup", "--dry-run"]);
	assert.equal(stderr, "");
	assert.equal(status, 0);
	assert.match(stdout, /^Dry run: nothing is written\./);
	assert.match(stdout, /work: would use entraws/);
	assert.deepEqual(snapshot(), before);
});
