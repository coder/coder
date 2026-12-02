export type FilterValues = Record<string, string | undefined>;

// Matches `key:"quoted value"` or `key:bareValue` tokens. Keys allow hyphens so
// documented backend filters like `has-agent:connected` parse as one token.
export const FILTER_TOKEN_RE = /([\w-]+):"([^"]+)"|([\w-]+):(\S+)/g;

/** Parses each `key:value` token in a query, in order, with values unquoted. */
export const parseFilterTokens = (
	query: string,
): Array<{ key: string; value: string }> => {
	const tokens: Array<{ key: string; value: string }> = [];
	for (const match of query.matchAll(FILTER_TOKEN_RE)) {
		const key = match[1] ?? match[3];
		const value = match[2] ?? match[4];
		if (key && value) {
			tokens.push({ key, value });
		}
	}
	return tokens;
};

export const parseFilterQuery = (filterQuery: string): FilterValues => {
	if (filterQuery === "") {
		return {};
	}

	const result: FilterValues = {};
	for (const { key, value } of parseFilterTokens(filterQuery)) {
		result[key] = value;
	}

	return result;
};

// Values containing spaces or colons must be quoted: the backend query
// parser splits unquoted elements on ':' and rejects more than one colon.
export const needsQuotes = (value: string): boolean =>
	value.includes(" ") || value.includes(":");

/**
 * Trims the quotes around each key in a query, as the backend does, so
 * `"owner":alice` parses as `owner:alice`.
 */
export const unquoteFilterKeys = (query: string): string =>
	query.replace(/"*([\w-]+)"*:/g, "$1:");

export const stringifyFilter = (filterValue: FilterValues): string => {
	let result = "";

	for (const key in filterValue) {
		const value = filterValue[key];
		if (value) {
			result += needsQuotes(value) ? `${key}:"${value}" ` : `${key}:${value} `;
		}
	}

	return result.trim();
};
