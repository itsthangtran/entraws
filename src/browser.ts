import { spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdirSync } from "node:fs";
import { type Cdp, connect } from "./cdp.ts";
import { UserError } from "./config.ts";

const BROWSERS = [
	"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
];
const SAML_URLS = [
	"https://signin.aws.amazon.com/saml",
	"https://signin.aws.amazon.com.mcas.ms/saml",
];
const SIGNALS = ["SIGINT", "SIGTERM", "SIGHUP"] as const;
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
	timeoutMs: number;
}

export interface CaptureOptions extends SamlWait {
	headless: boolean;
	userDataDir: string;
}

export interface Browser {
	cdp: Cdp;
	close(): Promise<void>;
}

interface PausedRequest {
	requestId: string;
	networkId?: string;
	request: { method: string; postData?: string };
}

export function findBrowser(): string {
	const configured = process.env.ENTRAWS_BROWSER;
	if (configured) {
		if (existsSync(configured)) return configured;
		throw new UserError(`ENTRAWS_BROWSER does not exist: ${configured}`);
	}
	const found = BROWSERS.find((path) => existsSync(path));
	if (found) return found;
	throw new UserError(
		"Install Google Chrome or Microsoft Edge, or set ENTRAWS_BROWSER to a Chromium browser.",
	);
}

export function launch(userDataDir: string, headless: boolean): Browser {
	const path = findBrowser();
	mkdirSync(userDataDir, { recursive: true, mode: 0o700 });
	const child = spawn(
		path,
		[
			"--remote-debugging-pipe",
			`--user-data-dir=${userDataDir}`,
			"--no-first-run",
			"--no-default-browser-check",
			"--window-size=520,720",
			...(headless ? ["--headless=new"] : []),
			"about:blank",
		],
		{ stdio: ["ignore", "ignore", "ignore", "pipe", "pipe"] },
	);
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
	const timer = setTimeout(
		() => result.reject(new Timeout("Sign-in timed out.")),
		wait.timeoutMs,
	);
	cdp.closed.then(cancel);

	const readSaml = async (paused: PausedRequest) => {
		if (paused.request.method !== "POST") return undefined;
		const body =
			paused.request.postData ??
			(
				await cdp.send<{ postData: string }>(
					"Network.getRequestPostData",
					{ requestId: paused.networkId },
					sessionId,
				)
			).postData;
		const saml = new URLSearchParams(body).get("SAMLResponse");
		if (!saml) return undefined;
		const xml = Buffer.from(saml, "base64").toString("utf8");
		return xml.includes(`InResponseTo="id${wait.requestId}"`)
			? saml
			: undefined;
	};

	const handlePaused = async (paused: PausedRequest) => {
		const { requestId } = paused;
		const saml = await readSaml(paused).catch(() => undefined);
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
		const attached = await cdp.send<{ sessionId: string }>(
			"Target.attachToTarget",
			{ targetId, flatten: true },
		);
		sessionId = attached.sessionId;
		await cdp.send("Network.enable", {}, sessionId);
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
		if (errorText) {
			throw new UserError(
				"Cannot reach login.microsoftonline.com. Check your network or VPN.",
			);
		}
	};
	start().catch(result.reject);

	try {
		return await result.promise;
	} finally {
		clearTimeout(timer);
	}
}

export async function captureSaml(options: CaptureOptions): Promise<string> {
	const browser = launch(options.userDataDir, options.headless);
	let interrupted = false;
	const interrupt = () => {
		interrupted = true;
		void browser.close();
	};
	for (const signal of SIGNALS) process.on(signal, interrupt);
	try {
		return await waitForSaml(browser.cdp, options);
	} finally {
		await browser.close();
		for (const signal of SIGNALS) process.off(signal, interrupt);
		if (interrupted) process.exit(130);
	}
}
