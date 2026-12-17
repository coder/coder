import type { FoundationOutput } from "#/api/typesGenerated";
import { droppedOutputs } from "./droppedOutputs";

const mockNamespace: FoundationOutput = {
	name: "namespace",
	type: "string",
	sensitive: false,
	value: "coder-workspaces",
};
const mockCluster: FoundationOutput = {
	name: "cluster",
	type: ["object", { endpoint: "string", port: "number" }],
	sensitive: false,
	value: { endpoint: "https://cluster.example.com", port: 6443 },
};
const mockToken: FoundationOutput = {
	name: "token",
	type: "string",
	sensitive: true,
};
const mockOutputs = [mockToken, mockNamespace, mockCluster];

describe("droppedOutputs", () => {
	it.each<[string, FoundationOutput[], string[]]>([
		[
			"nothing when each output keeps its name, type and sensitivity",
			[
				{ ...mockNamespace, value: "other" },
				{
					...mockCluster,
					type: ["object", { port: "number", endpoint: "string" }],
					value: undefined,
				},
				mockToken,
				{ name: "region", type: "string", sensitive: false },
			],
			[],
		],
		["an output under another name", [mockNamespace, mockCluster], ["token"]],
		[
			"an output of another type",
			[
				mockNamespace,
				{ ...mockCluster, type: ["object", { endpoint: "string" }] },
				mockToken,
			],
			["cluster"],
		],
		[
			"an output of another sensitivity",
			[mockNamespace, mockCluster, { ...mockToken, sensitive: false }],
			["token"],
		],
		[
			"every output, in order, for no foundation",
			[],
			["cluster", "namespace", "token"],
		],
	])("returns %s", (_, next, expected) => {
		expect(droppedOutputs(mockOutputs, next)).toEqual(expected);
	});
});
