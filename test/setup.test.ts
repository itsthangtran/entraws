import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import fs, {
	existsSync,
	lstatSync,
	mkdirSync,
	mkdtempSync,
	readdirSync,
	readFileSync,
	rmSync,
	statSync,
	symlinkSync,
	writeFileSync,
} from "node:fs";
import { syncBuiltinESMExports } from "node:module";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import { after, test } from "node:test";
import { UserError } from "../src/config.ts";
import { type SetupOptions, setup, writeLauncher } from "../src/setup.ts";

const WINDOWS = process.platform === "win32";
const LAUNCHER = join(".entraws", "bin", WINDOWS ? "entraws.cmd" : "entraws");

const homes: string[] = [];
after(() => {
	for (const home of homes) rmSync(home, { recursive: true, force: true });
});

const AZURE = "azure_tenant_id=example.com\nazure_app_id_uri=https://x\n";
const TEMPORARY =
	"aws_access_key_id=ASIAFAKE\naws_secret_access_key=fake\naws_session_token=fake\n";
const LONG_LIVED = "aws_access_key_id=AKIAFAKE\naws_secret_access_key=fake\n";

function assertMode(path: string, mode: number) {
	if (!WINDOWS) assert.equal(statSync(path).mode & 0o777, mode);
}

/** Fails every rename to a file with this name, the same way on every system. */
function failRename(name: string): () => void {
	const rename = fs.renameSync;
	fs.renameSync = (from, to) => {
		if (basename(String(to)) !== name) return rename(from, to);
		throw Object.assign(new Error("permission denied"), { code: "EACCES" });
	};
	syncBuiltinESMExports();
	return () => {
		fs.renameSync = rename;
		syncBuiltinESMExports();
	};
}

function prepare(
	config: string,
	credentials?: string,
	prefix = "entraws-setup-",
) {
	const home = mkdtempSync(join(tmpdir(), prefix));
	homes.push(home);
	const options: SetupOptions = {
		home,
		nodePath: process.execPath,
		cliPath: join(home, "cli.js"),
		configFile: join(home, "config"),
		credentialsFile: join(home, "credentials"),
		dryRun: false,
	};
	writeFileSync(options.configFile, config, { mode: 0o640 });
	if (credentials !== undefined) {
		writeFileSync(options.credentialsFile, credentials, { mode: 0o600 });
	}
	return {
		options,
		home,
		config: () => readFileSync(options.configFile, "utf8"),
		credentials: () => readFileSync(options.credentialsFile, "utf8"),
		line: (name: string) =>
			`credential_process = ${join(home, LAUNCHER)} credentials --profile ${name}`,
	};
}

test("migrates profiles once and keeps everything else", () => {
	const nested = "s3 =\n  max_concurrent_requests = 5\n";
	const t = prepare(
		`# top\n[default]\n${AZURE}\n[profile stage]\n${AZURE}${nested}# note about prod\n\n[profile other]\nregion=x\n[sso-session s]\n${AZURE}`,
		`[stage]\n${TEMPORARY}\n# mine\n[other]\n${TEMPORARY}[default]\n${LONG_LIVED}`,
	);
	const original = t.config();
	const report = setup(t.options).join("\n");
	const migrated = `# top\n[default]\n${AZURE}${t.line("default")}\n\n[profile stage]\n${AZURE}${nested}${t.line("stage")}\n# note about prod\n\n[profile other]\nregion=x\n[sso-session s]\n${AZURE}`;
	assert.equal(t.config(), migrated);
	assert.equal(
		t.credentials(),
		`# mine\n[other]\n${TEMPORARY}[default]\n${LONG_LIVED}`,
	);
	assert.match(report, /^stage: now uses entraws; removed its temporary keys/m);
	assert.match(report, /default still uses the keys in .*they win over/);
	assert.doesNotMatch(report, /FAKE|fake/);
	assertMode(t.options.configFile, 0o640);

	const backup = `${t.options.configFile}.before-entraws`;
	assert.ok(report.includes(backup));
	assert.equal(readFileSync(backup, "utf8"), original);
	assertMode(backup, 0o600);
	assert.ok(!existsSync(`${t.options.credentialsFile}.before-entraws`));

	const again = setup(t.options).join("\n");
	assert.match(again, /^stage: already uses entraws$/m);
	assert.doesNotMatch(again, /Backup/);
	assert.equal(t.config(), migrated);
	assert.deepEqual(readdirSync(t.home).sort(), [
		".entraws",
		"config",
		"config.before-entraws",
		"credentials",
	]);
});

test("updates an old entraws line and leaves other processes alone", () => {
	const other = "credential_process = /opt/other --profile a\n";
	const t = prepare(
		`[profile a]\n${AZURE}${other}[profile b]\ncredential_process=/old/entraws credentials --profile b\n${AZURE}`,
		`[a]\n${TEMPORARY}`,
	);
	const report = setup(t.options).join("\n");
	assert.equal(
		t.config(),
		`[profile a]\n${AZURE}${other}[profile b]\n${t.line("b")}\n${AZURE}`,
	);
	assert.equal(t.credentials(), `[a]\n${TEMPORARY}`);
	assert.match(report, /^a: left alone/m);
});

test("keeps CRLF and a missing final newline", () => {
	const crlf = AZURE.replaceAll("\n", "\r\n");
	const windows = prepare(`[profile a]\r\n${crlf}\r\n[profile b]\r\n${crlf}`);
	setup(windows.options);
	assert.equal(
		windows.config(),
		`[profile a]\r\n${crlf}${windows.line("a")}\r\n\r\n[profile b]\r\n${crlf}${windows.line("b")}\r\n`,
	);
	const open = prepare(`[profile a]\n${AZURE.trimEnd()}`);
	setup(open.options);
	assert.equal(open.config(), `[profile a]\n${AZURE}${open.line("a")}`);
	const openCrlf = prepare(`[profile a]\r\n${crlf.trimEnd()}`);
	setup(openCrlf.options);
	assert.equal(
		openCrlf.config(),
		`[profile a]\r\n${crlf}${openCrlf.line("a")}`,
	);
});

test("removes only the temporary keys from a section with other settings", () => {
	const t = prepare(
		`[profile a]\n${AZURE}`,
		`[a]\n# old: aws_access_key_id=AKIAFAKE\nregion=eu-west-1\n${TEMPORARY}aws_expiration=2026-01-01T00:00:00.000Z\n`,
	);
	setup(t.options);
	assert.equal(
		t.credentials(),
		"[a]\n# old: aws_access_key_id=AKIAFAKE\nregion=eu-west-1\n",
	);
});

test("leaves a saved password out of the backup", () => {
	const t = prepare(`[profile a]\n${AZURE}azure_default_password=hunter2\n`);
	assert.match(setup(t.options).join("\n"), /azure_default_password/);
	assert.equal(
		readFileSync(`${t.options.configFile}.before-entraws`, "utf8"),
		`[profile a]\n${AZURE}`,
	);
});

test("skips unsafe names and warns about a saved password", () => {
	const text = `[profile x;id]\n${AZURE}azure_default_password=hunter2\n`;
	const t = prepare(text);
	const report = setup(t.options).join("\n");
	assert.equal(t.config(), text);
	assert.match(report, /^x;id: skipped/m);
	assert.match(report, /azure_default_password/);
	assert.doesNotMatch(report, /hunter2/);
});

test("a dry run writes nothing", () => {
	const t = prepare(`[profile a]\n${AZURE}`, `[a]\n${TEMPORARY}`);
	const report = setup({ ...t.options, dryRun: true }).join("\n");
	assert.match(report, /^a: would use entraws; would remove/m);
	assert.equal(t.config(), `[profile a]\n${AZURE}`);
	assert.equal(t.credentials(), `[a]\n${TEMPORARY}`);
	assert.deepEqual(readdirSync(t.home).sort(), ["config", "credentials"]);
});

test("keeps the first backup", () => {
	const t = prepare(`[profile a]\n${AZURE}`);
	const first = t.config();
	setup(t.options);
	writeFileSync(t.options.configFile, `${t.config()}[profile b]\n${AZURE}`);
	assert.match(setup(t.options).join("\n"), /^Earlier backup kept: /m);
	const backup = `${t.options.configFile}.before-entraws`;
	assert.equal(readFileSync(backup, "utf8"), first);
});

test("a rerun finishes after the credentials file could not be written", () => {
	const t = prepare(`[profile a]\n${AZURE}`);
	const folder = join(t.home, "locked");
	mkdirSync(folder);
	const credentialsFile = join(folder, "credentials");
	writeFileSync(credentialsFile, `[a]\n${TEMPORARY}`);
	const options = { ...t.options, credentialsFile };
	const restore = failRename("credentials");
	try {
		assert.throws(
			() => setup(options),
			(error) =>
				error instanceof UserError && /setup again/.test(error.message),
		);
	} finally {
		restore();
	}
	assert.deepEqual(readdirSync(folder), ["credentials"]);
	setup(options);
	assert.equal(readFileSync(credentialsFile, "utf8"), "");
});

test("writes through a symlinked config", () => {
	const t = prepare(`[profile a]\n${AZURE}`);
	const link = join(t.home, "link");
	symlinkSync(t.options.configFile, link);
	setup({ ...t.options, configFile: link });
	assert.ok(lstatSync(link).isSymbolicLink());
	assert.ok(t.config().includes(t.line("a")));
});

test("refuses npx and a home path that AWS tools cannot run", () => {
	const { options } = prepare(`[profile a]\n${AZURE}`);
	for (const bad of [
		{ cliPath: "/x/_npx/1/cli.js" },
		{ home: "/Users/my name" },
		{ home: "/Users/o'neil" },
	]) {
		assert.throws(() => setup({ ...options, ...bad }), UserError);
	}
});

test("a home path with a space works only through a short Windows name", () => {
	const t = prepare(`[profile a]\n${AZURE}`, undefined, "entraws set up-");
	if (!WINDOWS) {
		assert.throws(() => setup(t.options), UserError);
		return;
	}
	setup(t.options);
	const command = /^credential_process = (\S+) credentials --profile a$/m.exec(
		t.config(),
	)?.[1];
	assert.ok(command && existsSync(command));
	assert.ok(existsSync(join(t.home, LAUNCHER)));
});

test("the launcher survives a removed Node and reports a removed CLI", () => {
	const { home } = prepare("");
	const cli = join(home, "it's 100% cli.js");
	const launcher = join(home, LAUNCHER);
	const run = (path = process.env.PATH) =>
		spawnSync(WINDOWS ? `"${launcher}" "a b" c` : `'${launcher}' 'a b' c`, {
			encoding: "utf8",
			env: { ...process.env, PATH: path },
			shell: true,
		});
	writeFileSync(cli, "console.log(JSON.stringify(process.argv.slice(2)))");
	writeLauncher(home, process.execPath, cli);
	assert.equal(run().stdout, '["a b","c"]\n');
	assertMode(launcher, 0o755);

	writeLauncher(home, "/gone/node", cli);
	assert.equal(run().stdout, '["a b","c"]\n');
	const noNode = run("/nowhere");
	assert.equal(noNode.status, 1);
	assert.match(noNode.stderr, /npm install -g entraws && entraws setup/);

	rmSync(cli);
	const noCli = run();
	assert.equal(noCli.status, 1);
	assert.equal(noCli.stdout, "");
	assert.match(noCli.stderr, /npm install -g entraws && entraws setup/);
});
