import type { ChildProcess } from "node:child_process";
import type { Readable, Writable } from "node:stream";
import { StringDecoder } from "node:string_decoder";

export interface CdpEvent {
	method: string;
	params: Record<string, unknown>;
	sessionId?: string;
}

export interface Cdp {
	send<T = unknown>(
		method: string,
		params?: object,
		sessionId?: string,
	): Promise<T>;
	on(listener: (event: CdpEvent) => void): void;
	/** Resolves with an error only when the browser could not start. */
	closed: Promise<Error | undefined>;
}

interface Reply {
	id: number;
	result?: unknown;
	error?: { message: string };
}

export function connect(child: ChildProcess): Cdp {
	const input = child.stdio[3] as Writable;
	const output = child.stdio[4] as Readable;
	const pending = new Map<number, PromiseWithResolvers<unknown>>();
	const listeners: ((event: CdpEvent) => void)[] = [];
	const { promise: closed, resolve: resolveClosed } = Promise.withResolvers<
		Error | undefined
	>();
	const decoder = new StringDecoder("utf8");
	let buffer = "";
	let lastId = 0;
	let ended = false;
	let answered = false;

	const end = (startError?: Error) => {
		if (ended) return;
		ended = true;
		resolveClosed(
			startError ??
				(answered
					? undefined
					: new Error(
							"it closed before it answered. The company policy RemoteDebuggingAllowed may block entraws, or the browser cannot use ~/.entraws/chrome",
						)),
		);
		for (const call of pending.values()) {
			call.reject(new Error("The browser closed"));
		}
		pending.clear();
	};

	const receive = (text: string) => {
		const message: Reply | CdpEvent = JSON.parse(text);
		if (!("id" in message)) {
			for (const listener of listeners) listener(message);
			return;
		}
		const call = pending.get(message.id);
		pending.delete(message.id);
		if (message.error) call?.reject(new Error(message.error.message));
		else call?.resolve(message.result);
	};

	output.on("data", (chunk: Buffer) => {
		const parts = (buffer + decoder.write(chunk)).split("\0");
		buffer = parts.pop() ?? "";
		if (parts.length > 0) answered = true;
		for (const part of parts) receive(part);
	});
	output.on("end", () => end());
	output.on("error", () => end());
	input.on("error", () => end());
	child.on("error", (error) => end(error));
	child.on("exit", () => end());

	return {
		closed,
		on: (listener) => {
			listeners.push(listener);
		},
		send: <T>(method: string, params: object = {}, sessionId?: string) => {
			if (ended) return Promise.reject(new Error("The browser closed"));
			const id = ++lastId;
			const call = Promise.withResolvers<unknown>();
			pending.set(id, call);
			input.write(`${JSON.stringify({ id, method, params, sessionId })}\0`);
			return call.promise as Promise<T>;
		},
	};
}
