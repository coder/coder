import { describe, expect, it } from "vitest";
import { splitSearchQuery } from "./filters";

describe("splitSearchQuery", () => {
	it.each([
		{
			name: "splits on the delimiter",
			query: "owner:me template:docker",
			delimiter: " ",
			expected: ["owner:me", "template:docker"],
		},
		{
			name: "drops empty parts",
			query: " a  b ",
			delimiter: " ",
			expected: ["a", "b"],
		},
		{
			name: "keeps a delimiter inside quotes",
			query: 'name:"a b" c',
			delimiter: " ",
			expected: ['name:"a b"', "c"],
			keepQuotes: true,
		},
		{
			name: "toggles quoting on every quote",
			query: 'k:y" k:"z owner:alice"',
			delimiter: " ",
			expected: ['k:y" k:"z', 'owner:alice"'],
			keepQuotes: true,
		},
		{
			name: "trims quotes from the ends of each part",
			query: '"owner":""alice""',
			delimiter: ":",
			expected: ["owner", "alice"],
		},
		{
			name: "keeps quotes when asked",
			query: '"owner":alice',
			delimiter: ":",
			expected: ['"owner"', "alice"],
			keepQuotes: true,
		},
	])("$name", ({ query, delimiter, expected, keepQuotes }) => {
		expect(splitSearchQuery(query, delimiter, { keepQuotes })).toEqual(
			expected,
		);
	});
});
