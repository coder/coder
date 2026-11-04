import type {
	FoundationOutputChange,
	FoundationResourceChange,
} from "#/api/typesGenerated";
import {
	describeResourceChangeCount,
	getOutputChangeKind,
	groupResourceChanges,
	type OutputChangeKind,
	type ResourceChangeKind,
} from "./planChanges";

const mockOutputChange: FoundationOutputChange = {
	name: "namespace",
	actions: ["update"],
	after_unknown: false,
	sensitive: false,
};

describe("groupResourceChanges", () => {
	it("groups changes destructive first and drops empty groups", () => {
		const changes: FoundationResourceChange[] = [
			{ address: "a.created", actions: ["create"] },
			{ address: "a.replaced", actions: ["create", "delete"] },
			{ address: "a.deleted", actions: ["delete"] },
			{ address: "a.also_created", actions: ["create"] },
		];
		const groups = groupResourceChanges(changes);

		expect(
			groups.map((group) => ({
				kind: group.kind,
				addresses: group.changes.map((change) => change.address),
			})),
		).toEqual([
			{ kind: "delete", addresses: ["a.deleted"] },
			{ kind: "replace", addresses: ["a.replaced"] },
			{ kind: "create", addresses: ["a.created", "a.also_created"] },
		]);
	});

	it.each<[string[], ResourceChangeKind]>([
		[["create"], "create"],
		[["update"], "update"],
		[["delete"], "delete"],
		[["delete", "create"], "replace"],
		[["create", "delete"], "replace"],
		[["no-op"], "import"],
		[["read"], "other"],
	])("puts a change with actions %j in the %s group", (actions, kind) => {
		expect(groupResourceChanges([{ address: "a.b", actions }])).toEqual([
			{ kind, changes: [{ address: "a.b", actions }] },
		]);
	});
});

describe("getOutputChangeKind", () => {
	it.each<[string[], OutputChangeKind]>([
		[["create"], "added"],
		[["update"], "changed"],
		[["delete"], "removed"],
		[["delete", "create"], "changed"],
		[["no-op"], "unchanged"],
	])("classifies %j as %s", (actions, kind) => {
		expect(getOutputChangeKind({ ...mockOutputChange, actions })).toBe(kind);
	});
});

describe("describeResourceChangeCount", () => {
	it.each<[[ResourceChangeKind, number], string]>([
		[["replace", 1], "1 to replace"],
		[["create", 1200], "1,200 to create"],
		[["other", 1], "1 other change"],
		[["other", 2], "2 other changes"],
	])("describes %j as %s", (args, description) => {
		expect(describeResourceChangeCount(...args)).toBe(description);
	});
});
