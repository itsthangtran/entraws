import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

export class UserError extends Error {
	override name = "UserError";
}

export interface Profile {
	name: string;
	tenantId: string;
	appIdUri: string;
	roleArn?: string;
	durationSeconds: number;
	region: string;
}

export function configPath(env: NodeJS.ProcessEnv): string {
	return env.AWS_CONFIG_FILE || join(homedir(), ".aws", "config");
}

export function checkProfileName(name: string): void {
	if (!/^[A-Za-z0-9_][A-Za-z0-9_.@-]*$/.test(name)) {
		throw new UserError(
			`Invalid profile name ${JSON.stringify(name)}. Use letters, digits and _ . @ - only.`,
		);
	}
}

function readText(file: string): string {
	try {
		return readFileSync(file, "utf8");
	} catch (error) {
		if ((error as NodeJS.ErrnoException).code === "ENOENT") {
			throw new UserError(`${file} does not exist.`);
		}
		throw error;
	}
}

function readSection(
	text: string,
	header: string,
): Map<string, string> | undefined {
	let section: Map<string, string> | undefined;
	let inside = false;
	for (const line of text.split(/\r?\n/)) {
		if (/^(\s|[#;]|$)/.test(line)) continue;
		if (line.startsWith("[")) {
			inside =
				/^\[\s*(.*?)\s*\]/.exec(line)?.[1]?.replace(/\s+/, " ") === header;
			if (inside) section ??= new Map();
			continue;
		}
		const equals = line.indexOf("=");
		if (!inside || equals < 0) continue;
		const key = line.slice(0, equals).trim();
		if (key === "azure_default_password") continue;
		const value = line.slice(equals + 1).trim();
		section?.set(
			key,
			key.startsWith("azure_") ? value.replace(/\\([#;\\])/g, "$1") : value,
		);
	}
	return section;
}

export function readProfile(name: string, env: NodeJS.ProcessEnv): Profile {
	checkProfileName(name);
	const file = configPath(env);
	const section = readSection(
		readText(file),
		name === "default" ? "default" : `profile ${name}`,
	);
	if (!section) throw new UserError(`Profile ${name} is not in ${file}.`);

	const required = (key: string): string => {
		const value = section.get(key);
		if (!value) {
			throw new UserError(`${key} is missing for profile ${name} in ${file}.`);
		}
		return value;
	};

	const tenantId = required("azure_tenant_id");
	if (!/^[A-Za-z0-9.-]+$/.test(tenantId)) {
		throw new UserError(
			`azure_tenant_id for profile ${name} must be a UUID or a domain.`,
		);
	}
	const appIdUri = required("azure_app_id_uri");

	const roleArn = section.get("azure_default_role_arn") || undefined;
	if (roleArn && !/^arn:aws:iam::\d{12}:role\/[\w+=,.@/-]+$/.test(roleArn)) {
		throw new UserError(
			`azure_default_role_arn for profile ${name} must look like arn:aws:iam::<12 digits>:role/<name>.`,
		);
	}

	const hours = Number(section.get("azure_default_duration_hours") || "1");
	if (!(hours >= 0.25 && hours <= 12)) {
		throw new UserError(
			`azure_default_duration_hours for profile ${name} must be a number from 0.25 to 12.`,
		);
	}

	const region = section.get("region") || "us-east-1";
	if (/^(cn|us-gov)-/.test(region)) {
		throw new UserError("GovCloud and China are not supported.");
	}
	if (!/^[a-z0-9-]+$/.test(region)) {
		throw new UserError(`region for profile ${name} is not an AWS region.`);
	}

	return {
		name,
		tenantId,
		appIdUri,
		...(roleArn && { roleArn }),
		durationSeconds: Math.round(hours * 3600),
		region,
	};
}
