import { type ChildProcess, spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdirSync } from "node:fs";
import { delimiter, join } from "node:path";
import { type Cdp, connect } from "./cdp.ts";
import { UserError } from "./errors.ts";

const SAML_URLS = [
	"https://signin.aws.amazon.com/saml",
	"https://signin.aws.amazon.com.mcas.ms/saml",
];
// The first start after a boot can take over 20 seconds.
const START_MS = 40_000;
const EXIT_WAIT_MS = 5000;

export class Timeout extends UserError {
	override name = "Timeout";
}

export class Cancelled extends UserError {
	override name = "Cancelled";
}

export interface SamlWait {
	url: string;
	requestId: string;
	/** Counted from the moment the browser is ready. */
	timeoutMs: number;
}

export interface CaptureOptions extends SamlWait {
	headless: boolean;
	userDataDir: string;
	signal: AbortSignal;
}

export interface Browser {
	cdp: Cdp;
	close(): Promise<void>;
}

interface PausedRequest {
	requestId: string;
	request: { method: string; postData?: string };
}

function browserPaths(): string[] {
	const { env, platform } = process;
	if (platform === "darwin") {
		return [
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		];
	}
	if (platform === "win32") {
		const roots = [
			env.LOCALAPPDATA,
			env.ProgramFiles,
			env["ProgramFiles(x86)"],
		].filter((root) => root !== undefined);
		return [
			"Google\\Chrome\\Application\\chrome.exe",
			"Microsoft\\Edge\\Application\\msedge.exe",
		].flatMap((path) => roots.map((root) => join(root, path)));
	}
	const folders = (env.PATH ?? "").split(delimiter).filter(Boolean);
	// Chromium from Snap cannot write to a hidden folder such as ~/.entraws.
	const chromium = existsSync("/snap/bin/chromium")
		? []
		: ["chromium", "chromium-browser"];
	return [
		"/opt/google/chrome/chrome",
		"/opt/microsoft/msedge/msedge",
		...chromium.flatMap((name) => folders.map((folder) => join(folder, name))),
	];
}

function hasScreen(): boolean {
	const { env, platform } = process;
	return platform !== "linux" || Boolean(env.DISPLAY || env.WAYLAND_DISPLAY);
}

function startBrowser(path: string, args: string[]): ChildProcess {
	try {
		return spawn(path, args, {
			stdio: ["ignore", "ignore", "ignore", "pipe", "pipe"],
		});
	} catch (error) {
		// Windows throws here for a file that is not a program.
		throw new UserError(
			`Cannot start the browser: ${(error as Error).message}`,
		);
	}
}

export function findBrowser(): string {
	const configured = process.env.ENTRAWS_BROWSER;
	if (configured) {
		if (existsSync(configured)) return configured;
		throw new UserError(`ENTRAWS_BROWSER does not exist: ${configured}`);
	}
	const found = browserPaths().find((path) => existsSync(path));
	if (found) return found;
	throw new UserError(
		"Install Google Chrome or Microsoft Edge, or set ENTRAWS_BROWSER to a Chromium browser.",
	);
}

export function launch(userDataDir: string, headless: boolean): Browser {
	if (!headless && !hasScreen()) {
		throw new UserError(
			"Sign-in needs a browser window, and this session has no display. Run entraws login on the desktop.",
		);
	}
	const path = findBrowser();
	mkdirSync(userDataDir, { recursive: true, mode: 0o700 });
	const child = startBrowser(path, [
		"--remote-debugging-pipe",
		`--user-data-dir=${userDataDir}`,
		"--no-first-run",
		"--no-default-browser-check",
		"--window-size=520,720",
		...(headless ? ["--headless=new"] : []),
		// Without this, Chrome started as administrator restarts itself and drops the pipe.
		...(process.platform === "win32" ? ["--do-not-de-elevate"] : []),
		"about:blank",
	]);
	const cdp = connect(child);

	const stop = async () => {
		if (child.pid === undefined) return;
		if (child.exitCode !== null || child.signalCode !== null) return;
		const exited = once(child, "exit");
		cdp.send("Browser.close").catch(() => {});
		const timer = setTimeout(() => child.kill("SIGKILL"), EXIT_WAIT_MS);
		await exited;
		clearTimeout(timer);
	};
	let stopping: Promise<void> | undefined;
	return {
		cdp,
		close: () => {
			stopping ??= stop();
			return stopping;
		},
	};
}

export async function waitForSaml(cdp: Cdp, wait: SamlWait): Promise<string> {
	const result = Promise.withResolvers<string>();
	const page = Promise.withResolvers<string>();
	let targetId: string | undefined;
	let sessionId: string | undefined;

	const cancel = () => result.reject(new Cancelled("Sign-in was cancelled."));
	let finished = false;
	let timer: NodeJS.Timeout | undefined;
	const limit = (ms: number, message: string) => {
		clearTimeout(timer);
		if (finished) return;
		timer = setTimeout(() => result.reject(new Timeout(message)), ms);
	};
	limit(START_MS, "The browser did not start in time.");
	cdp.closed.then((startError) => {
		if (!startError) cancel();
		else {
			result.reject(
				new UserError(`Cannot start the browser: ${startError.message}`),
			);
		}
	});

	const readSaml = ({ request }: PausedRequest) => {
		if (request.method !== "POST") return undefined;
		const saml = new URLSearchParams(request.postData).get("SAMLResponse");
		if (!saml) return undefined;
		const xml = Buffer.from(saml, "base64").toString("utf8");
		return xml.includes(`InResponseTo="id${wait.requestId}"`)
			? saml
			: undefined;
	};

	const handlePaused = async (paused: PausedRequest) => {
		const { requestId } = paused;
		const saml = readSaml(paused);
		if (saml === undefined) {
			await cdp.send("Fetch.continueRequest", { requestId }, sessionId);
			return;
		}
		const body = Buffer.from("Signed in. You can close this window.");
		await cdp
			.send(
				"Fetch.fulfillRequest",
				{ requestId, responseCode: 200, body: body.toString("base64") },
				sessionId,
			)
			.catch(() => {});
		result.resolve(saml);
	};

	cdp.on(({ method, params }) => {
		if (method === "Target.targetCreated") {
			const info = params.targetInfo as { targetId: string; type: string };
			if (info.type === "page") page.resolve(info.targetId);
		} else if (method === "Target.targetDestroyed") {
			if (params.targetId === targetId) cancel();
		} else if (method === "Fetch.requestPaused") {
			handlePaused(params as unknown as PausedRequest).catch(() => {});
		}
	});

	const start = async () => {
		await cdp.send("Target.setDiscoverTargets", { discover: true });
		targetId = await page.promise;
		limit(wait.timeoutMs, "Sign-in timed out.");
		const attached = await cdp.send<{ sessionId: string }>(
			"Target.attachToTarget",
			{ targetId, flatten: true },
		);
		sessionId = attached.sessionId;
		await cdp.send(
			"Fetch.enable",
			{ patterns: SAML_URLS.map((urlPattern) => ({ urlPattern })) },
			sessionId,
		);
		const { errorText } = await cdp.send<{ errorText?: string }>(
			"Page.navigate",
			{ url: wait.url },
			sessionId,
		);
		// An aborted load means the window closed; targetDestroyed reports that.
		if (errorText && errorText !== "net::ERR_ABORTED") {
			throw new UserError(
				"Cannot reach login.microsoftonline.com. Check your network or VPN.",
			);
		}
	};
	start().catch(result.reject);

	try {
		return await result.promise;
	} finally {
		finished = true;
		clearTimeout(timer);
	}
}

export async function captureSaml(options: CaptureOptions): Promise<string> {
	const { signal } = options;
	signal.throwIfAborted();
	const browser = launch(options.userDataDir, options.headless);
	const stop = () => void browser.close();
	signal.addEventListener("abort", stop, { once: true });
	try {
		return await waitForSaml(browser.cdp, options);
	} finally {
		signal.removeEventListener("abort", stop);
		await browser.close();
		signal.throwIfAborted();
	}
}
