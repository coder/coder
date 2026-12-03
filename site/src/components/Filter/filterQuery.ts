import { splitSearchQuery } from "#/utils/filters";

export type FilterValues = Record<string, string | undefined>;

/** A query token as written, with the key and unquoted value of a `key:value` token. */
type FilterToken =
	| { text: string; key: string; value: string }
	| { text: string; key?: undefined; value?: undefined };

/**
 * Splits a query into tokens the way the backend search parser does, lowercasing
 * keys. A value keeps any further colons, which the backend rejects.
 */
export const parseFilterTokens = (query: string): FilterToken[] => {
	const texts = splitSearchQuery(query, " ", { keepQuotes: true });
	return texts.map((text) => {
		const [key, ...parts] = splitSearchQuery(text, ":");
		const value = parts.join(":");
		return value ? { text, key: key.toLowerCase(), value } : { text };
	});
};

export const parseFilterQuery = (filterQuery: string): FilterValues => {
	const result: FilterValues = {};
	const tokens = parseFilterTokens(filterQuery);
	for (const { key, value } of tokens) {
		if (key) {
			result[key] = value;
		}
	}

	return result;
};

// Values containing spaces or colons must be quoted: the backend query
// parser splits unquoted elements on ':' and rejects more than one colon.
export const needsQuotes = (value: string): boolean =>
	value.includes(" ") || value.includes(":");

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
