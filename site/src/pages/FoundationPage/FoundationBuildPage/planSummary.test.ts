import type {
	FoundationBuild,
	FoundationResourceChange,
} from "#/api/typesGenerated";
import {
	MockFoundationApplyBuild,
	MockFoundationPlanBuild,
} from "#/testHelpers/foundations";
import {
	changedOutputs,
	planCounts,
	planDiffLines,
	planRunBy,
} from "./planSummary";

describe("planCounts", () => {
	it("counts as Terraform counts", () => {
		const changes: FoundationResourceChange[] = [
			{ address: "a.created", actions: ["create"] },
			{ address: "a.updated", actions: ["update"] },
			{ address: "a.deleted", actions: ["delete"] },
			{ address: "a.replaced", actions: ["delete", "create"] },
			{ address: "a.replaced_first", actions: ["create", "delete"] },
			{ address: "a.unchanged", actions: ["no-op"] },
			{ address: "a.forgotten", actions: ["forget"] },
			{ address: "data.a.read", actions: ["read"] },
		];

		expect(planCounts(changes)).toEqual({
			add: 3,
			change: 1,
			destroy: 3,
			resources: 5,
		});
	});
});

describe("changedOutputs", () => {
	it("leaves out an output whose only action is no-op", () => {
		expect(
			changedOutputs([
				{
					name: "namespace",
					actions: ["no-op"],
					after_unknown: false,
					sensitive: false,
				},
				{
					name: "endpoint",
					actions: ["update"],
					after_unknown: true,
					sensitive: false,
				},
			]).map((output) => output.name),
		).toEqual(["endpoint"]);
	});
});

describe("planDiffLines", () => {
	it("gives the kind of each line after Terraform's actions line", () => {
		const diff = [
			"kubernetes_namespace.workspaces: Refreshing state...",
			"  - this line comes before the actions",
			"Terraform will perform the following actions:",
			"  # kubernetes_namespace.workspaces must be replaced",
			'-/+ resource "kubernetes_namespace" "workspaces" {',
			'      ~ id = "coder-workspaces" -> (known after apply)',
			'      ~ name = "coder-workspaces" -> "coder-dev" # forces replacement',
			"      + labels = {}",
			"      - annotations = {}",
			'        uid = "1234"',
			"    }",
			"",
			"Plan: 1 to add, 0 to change, 1 to destroy.",
		].join("\n");

		expect(planDiffLines(diff).map((line) => line.kind)).toEqual([
			"plain",
			"plain",
			"plain",
			"comment",
			"replace",
			"change",
			"replace",
			"add",
			"remove",
			"plain",
			"plain",
			"plain",
			"summary",
		]);
	});

	it("colours every line of a diff without the actions line", () => {
		expect(
			planDiffLines("  + to {\n  +/- resource {").map((line) => line.kind),
		).toEqual(["add", "replace"]);
	});
});

describe("planRunBy", () => {
	const mockAppliedPlan: FoundationBuild = {
		...MockFoundationPlanBuild,
		plan_review: { can_apply: false, blocked_reason: "stale", templates: [] },
	};
	const mockApply: FoundationBuild = {
		...MockFoundationApplyBuild,
		id: "test-foundation-build-15",
		build_number: 15,
		plan_build_id: MockFoundationPlanBuild.id,
	};

	it.each<[string, FoundationBuild, FoundationBuild | undefined]>([
		["a succeeded run", mockApply, mockApply],
		[
			"a run that failed on a provisioner",
			{ ...mockApply, job: { ...mockApply.job, status: "failed" } },
			{ ...mockApply, job: { ...mockApply.job, status: "failed" } },
		],
		[
			"a run canceled before a provisioner took it",
			{
				...mockApply,
				job: { ...mockApply.job, status: "canceled", worker_id: undefined },
			},
			undefined,
		],
		[
			"a run still pending",
			{
				...mockApply,
				job: { ...mockApply.job, status: "pending", worker_id: undefined },
			},
			undefined,
		],
	])("names %s", (_, build, expected) => {
		expect(planRunBy(mockAppliedPlan, [build])).toEqual(expected);
	});

	it("names no run of a Plan that can still apply", () => {
		expect(planRunBy(MockFoundationPlanBuild, [mockApply])).toBeUndefined();
	});
});
