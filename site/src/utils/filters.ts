import type { QueryClient } from "react-query";

export function prepareQuery(query: string): string;
export function prepareQuery(query: undefined): undefined;
export function prepareQuery(query: string | undefined): string | undefined;
export function prepareQuery(query?: string): string | undefined {
	return query?.trim().replace(/ {2,}/g, " ");
}

/** The slice of `QueryClient` the option loaders depend on. */
export type OptionsQueryClient = Pick<QueryClient, "fetchQuery">;

/**
 * Splits a search query on each `delimiter` outside double quotes, matching
 * the backend's `splitQueryParameterByDelimiter`: every `"` toggles quoting,
 * empty parts are dropped, and quotes are trimmed from the ends of each part
 * unless `keepQuotes` is set.
 */
export const splitSearchQuery = (
	query: string,
	delimiter: string,
	{ keepQuotes = false }: { keepQuotes?: boolean } = {},
): string[] => {
	const parts: string[] = [];
	let quoted = false;
	let part = "";
	for (const char of query) {
		if (char === '"') {
			quoted = !quoted;
		}
		if (!quoted && char === delimiter) {
			if (part) {
				parts.push(part);
			}
			part = "";
		} else {
			part += char;
		}
	}
	if (part) {
		parts.push(part);
	}
	return keepQuotes ? parts : parts.map((p) => p.replace(/^"+|"+$/g, ""));
};

/** Whether a free-text search term is the backend's `owner/name` workspace shorthand. */
export const isOwnerNameShorthand = (term: string): boolean =>
	splitSearchQuery(term, "/").length > 1;
