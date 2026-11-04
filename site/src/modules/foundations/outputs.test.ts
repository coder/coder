import type { FoundationOutput } from "#/api/typesGenerated";
import { MockFoundation, MockFoundationEdge } from "#/testHelpers/entities";
import {
	diffFoundationOutputs,
	formatOutputValue,
	isOutputsDiffEmpty,
	outputChangeRows,
} from "./outputs";

const [mockNamespace, mockCidrs, mockPassword] = MockFoundation.outputs;

const mockProxyUrl: FoundationOutput = {
	name: "proxy_url",
	type: "string",
	sensitive: false,
	value: "http://proxy:3128",
};

describe("diffFoundationOutputs", () => {
	it("reports no changes for the same outputs in another order", () => {
		const diff = diffFoundationOutputs(
			MockFoundation.outputs,
			[...MockFoundation.outputs].reverse(),
		);
		expect(isOutputsDiffEmpty(diff)).toBe(true);
	});

	it("lists outputs only one foundation publishes", () => {
		const diff = diffFoundationOutputs(
			[mockNamespace, mockPassword],
			[mockNamespace, mockProxyUrl],
		);
		expect(diff.added).toEqual([mockProxyUrl]);
		expect(diff.removed).toEqual([mockPassword]);
		expect(isOutputsDiffEmpty(diff)).toBe(false);
	});

	it("reports type changes, comparing types structurally", () => {
		const diff = diffFoundationOutputs(
			[mockNamespace, mockCidrs],
			[
				{
					...mockNamespace,
					type: ["list", "string"],
					value: ["coder-workspaces"],
				},
				{ ...mockCidrs, type: ["list", "string"] },
			],
		);
		expect(diff.typeChanged).toEqual([
			{ name: "namespace", before: "string", after: ["list", "string"] },
		]);
	});

	it("reports sensitivity changes without comparing hidden values", () => {
		const diff = diffFoundationOutputs(
			[mockNamespace, mockPassword],
			[
				{ name: "namespace", type: "string", sensitive: true },
				{ ...mockPassword, sensitive: false, value: "hunter2" },
			],
		);
		expect(diff.sensitivityChanged).toEqual([
			{ name: "namespace", before: false, after: true },
			{ name: "cache_password", before: true, after: false },
		]);
		expect(diff.valueChanged).toEqual([]);
	});

	it("reports public values that differ, comparing them structurally", () => {
		const diff = diffFoundationOutputs(MockFoundation.outputs, [
			{ ...mockNamespace, value: "shared-workspaces" },
			{ ...mockCidrs, value: ["10.0.0.0/16", "10.1.0.0/16"] },
			mockPassword,
		]);
		expect(diff.valueChanged).toEqual([
			{
				name: "namespace",
				before: "coder-workspaces",
				after: "shared-workspaces",
			},
		]);
	});
});

describe("outputChangeRows", () => {
	it("lists breaking changes first, without sensitive values", () => {
		const rows = outputChangeRows(
			diffFoundationOutputs(
				[...MockFoundation.outputs, mockProxyUrl],
				MockFoundationEdge.outputs.filter(
					(output) => output.name !== "proxy_url",
				),
			),
		);
		expect(rows).toEqual([
			{
				name: "proxy_url",
				change: "Removed",
				current: { value: "http://proxy:3128" },
				target: { status: "Not published" },
			},
			{
				name: "allowed_cidrs",
				change: "Type changed",
				current: { value: '["list","string"]' },
				target: { value: "string" },
			},
			{
				name: "cache_password",
				change: "Sensitivity changed",
				current: { status: "Sensitive" },
				target: { status: "Public" },
			},
			{
				name: "namespace",
				change: "Value changed",
				current: { value: "coder-workspaces" },
				target: { value: "edge-workspaces" },
			},
			{
				name: "allowed_cidrs",
				change: "Value changed",
				current: { value: '["10.0.0.0/16","10.1.0.0/16"]' },
				target: { value: "10.2.0.0/16" },
			},
		]);
	});

	it("shows an added sensitive output without its value", () => {
		const rows = outputChangeRows(
			diffFoundationOutputs([mockNamespace], [mockNamespace, mockPassword]),
		);
		expect(rows).toEqual([
			{
				name: "cache_password",
				change: "Added",
				current: { status: "Not published" },
				target: { status: "Sensitive" },
			},
		]);
	});
});

describe("formatOutputValue", () => {
	it("leaves strings unquoted and encodes other values as JSON", () => {
		expect(formatOutputValue("coder")).toBe("coder");
		expect(formatOutputValue(["list", "string"])).toBe('["list","string"]');
		expect(formatOutputValue(undefined)).toBe("null");
	});
});
