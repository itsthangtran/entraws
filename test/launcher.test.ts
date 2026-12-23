import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { writeLauncher } from "../src/launcher.ts";

const WINDOWS = process.platform === "win32";
const LAUNCHER = join(".entraws", "bin", WINDOWS ? "entraws.cmd" : "entraws");

const homes: string[] = [];
after(() => {
	for (const home of homes) rmSync(home, { recursive: true, force: true });
});

function assertMode(path: string, mode: number) {
	if (!WINDOWS) assert.equal(statSync(path).mode & 0o777, mode);
}

test("the launcher survives a removed Node and reports a removed CLI", () => {
	const home = mkdtempSync(join(tmpdir(), "entraws-launcher-"));
	homes.push(home);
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
