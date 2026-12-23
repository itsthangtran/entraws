#!/usr/bin/env node
// Starts the entraws program for this computer. The launcher that entraws 1.x
// wrote during setup also calls this file, so its path must not change.
import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { constants } from "node:os";
import { fileURLToPath } from "node:url";

const windows = process.platform === "win32";
const target = `${process.platform}-${process.arch}`;
const program = fileURLToPath(
	new URL(`../bin/${target}/entraws${windows ? ".exe" : ""}`, import.meta.url),
);

function fail(message) {
	console.error(`entraws: ${message}`);
	process.exit(1);
}

if (!existsSync(program)) {
	fail(`this package has no program for ${target}. Install it again.`);
}
let child;
try {
	child = spawn(program, process.argv.slice(2), {
		stdio: "inherit",
		// Without this, a parent that has no console gets a new window.
		windowsHide: true,
	});
} catch (error) {
	// Node throws here for a file that the system refuses to run.
	fail(error.message);
}
child.on("error", (error) => fail(error.message));

// The program closes the browser before it ends, so this process must outlive it.
const signals = ["SIGINT", "SIGTERM", "SIGHUP"];
if (windows) signals.push("SIGBREAK");
for (const signal of signals) {
	process.on(signal, () => {
		// On Windows the console tells the program itself, and kill would end it at once.
		if (!windows) child.kill(signal);
	});
}
child.on("exit", (code, signal) => {
	if (signal === null) {
		process.exitCode = code;
		return;
	}
	process.removeAllListeners(signal);
	// Node ignores some signals, such as SIGPIPE, and then ends with this code.
	process.exitCode = 128 + constants.signals[signal];
	process.kill(process.pid, signal);
});
