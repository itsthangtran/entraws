type ConfigLine =
	{ header: string } | { header?: undefined; key: string; value: string };

/** Returns nothing for blank lines, comments and indented lines. */
export function parseLine(line: string): ConfigLine | undefined {
	if (/^(\s|[#;]|$)/.test(line)) return undefined;
	if (line.startsWith("[")) {
		const header = /^\[\s*(.*?)\s*\]/.exec(line)?.[1] ?? "";
		return { header: header.replace(/\s+/, " ") };
	}
	const equals = line.indexOf("=");
	if (equals < 0) return undefined;
	return {
		key: line.slice(0, equals).trim(),
		value: line.slice(equals + 1).trim(),
	};
}

export interface Section {
	header: string;
	lines: string[];
}

export function splitSections(text: string): Section[] {
	const sections: Section[] = [{ header: "", lines: [] }];
	for (const line of text.match(/[^\n]*\n|[^\n]+$/g) ?? []) {
		const header = parseLine(line)?.header;
		if (header !== undefined) sections.push({ header, lines: [] });
		sections.at(-1)?.lines.push(line);
	}
	return sections;
}

export function joinSections(sections: Section[]): string {
	return sections.flatMap((section) => section.lines).join("");
}

export function keyOf(line: string): string | undefined {
	const parsed = parseLine(line);
	return parsed?.header === undefined ? parsed?.key : undefined;
}

export function findValue(section: Section, key: string): string | undefined {
	for (const line of section.lines) {
		const parsed = parseLine(line);
		if (parsed && parsed.header === undefined && parsed.key === key) {
			return parsed.value;
		}
	}
	return undefined;
}

export function lineEnding(line: string): string {
	return /\r?\n$/.exec(line)?.[0] ?? "";
}

/** The end of the last key, including the indented lines that belong to it. */
export function endOfKeys(section: Section): number {
	const last = section.lines.findLastIndex(
		(line) => parseLine(line) !== undefined || /^\s+\S/.test(line),
	);
	return last + 1;
}
