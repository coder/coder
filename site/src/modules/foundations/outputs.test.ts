import type { FoundationOutput } from "#/api/typesGenerated";
import { formatOutputType, outputValueCell } from "./outputs";

describe("formatOutputType", () => {
	it.each<[unknown, string]>([
		["string", "string"],
		[["list", "string"], "list(string)"],
		[["set", ["list", "bool"]], "set(list(bool))"],
		[["tuple", ["string", "number"]], "tuple([string, number])"],
		[
			["object", { name: "string", ports: ["list", "number"] }],
			"object({ name = string, ports = list(number) })",
		],
		[
			["object", { name: "string", zone: "string" }, ["zone"]],
			"object({ name = string, zone = optional(string) })",
		],
		["dynamic", "any"],
	])("writes %j as %s", (type, expected) => {
		expect(formatOutputType(type)).toBe(expected);
	});
});

describe("outputValueCell", () => {
	it.each<[string, FoundationOutput, ReturnType<typeof outputValueCell>]>([
		[
			"the value of an output",
			{ name: "namespace", type: "string", sensitive: false, value: "dev" },
			{ type: "value", text: "dev" },
		],
		[
			"the JSON of a value that is not a string",
			{
				name: "endpoint",
				type: ["object", { name: "string", ports: ["list", "number"] }],
				sensitive: false,
				value: { name: "x", ports: [80] },
			},
			{ type: "value", text: '{"name":"x","ports":[80]}' },
		],
		[
			"the pill of a sensitive output, even with a value",
			{ name: "token", type: "string", sensitive: true, value: "secret" },
			{ type: "sensitive" },
		],
	])("shows %s", (_, output, expected) => {
		expect(outputValueCell(output)).toEqual(expected);
	});
});
