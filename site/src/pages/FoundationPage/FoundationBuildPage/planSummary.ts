import type {
	FoundationBuild,
	FoundationOutputChange,
	FoundationResourceChange,
} from "#/api/typesGenerated";
import { isActiveFoundationBuild } from "#/modules/foundations/foundationBuildStatus";

type PlanCounts = {
	add: number;
	change: number;
	destroy: number;
	/** The resources counted in any of the three. */
	resources: number;
};

/**
 * Counts a plan's resource changes as Terraform counts them: a replace counts
 * once to add and once to destroy; no-op, read and forget count nowhere.
 */
export const planCounts = (
	changes: readonly FoundationResourceChange[],
): PlanCounts => {
	const counts: PlanCounts = { add: 0, change: 0, destroy: 0, resources: 0 };
	for (const { actions } of changes) {
		const isCreate = actions.includes("create");
		const isUpdate = actions.includes("update");
		const isDelete = actions.includes("delete");
		if (isCreate) {
			counts.add++;
		}
		if (isUpdate) {
			counts.change++;
		}
		if (isDelete) {
			counts.destroy++;
		}
		if (isCreate || isUpdate || isDelete) {
			counts.resources++;
		}
	}
	return counts;
};

/** The outputs a plan changes, without those whose only action is no-op. */
export const changedOutputs = (
	changes: readonly FoundationOutputChange[],
): FoundationOutputChange[] => {
	return changes.filter(
		({ actions }) => !actions.every((action) => action === "no-op"),
	);
};

/** Names an output's change, such as "Changed". */
export const outputChangeLabel = (actions: readonly string[]): string => {
	if (actions.includes("create") && actions.includes("delete")) {
		return "Replaced";
	}
	if (actions.includes("create")) {
		return "Added";
	}
	if (actions.includes("delete")) {
		return "Removed";
	}
	return "Changed";
};

/** How a line of a plan's diff is shown. */
type PlanDiffLineKind =
	| "add"
	| "remove"
	| "replace"
	| "change"
	| "comment"
	| "summary"
	| "plain";

type PlanDiffLine = { text: string; kind: PlanDiffLineKind };

const actionsLine = "Terraform will perform the following actions:";

/**
 * Splits Terraform's rendering of a plan into lines and gives each its kind.
 * Lines up to Terraform's actions line, when it has one, are plain.
 */
export const planDiffLines = (diff: string): PlanDiffLine[] => {
	const lines = diff.split("\n");
	const firstChange =
		lines.findIndex((line) => line.trim() === actionsLine) + 1;
	return lines.map((text, index) => ({
		text,
		kind: index < firstChange ? "plain" : planDiffLineKind(text),
	}));
};

const planDiffLineKind = (line: string): PlanDiffLineKind => {
	const text = line.trimStart();
	if (text.startsWith("Plan:")) {
		return "summary";
	}
	if (
		text.startsWith("-/+") ||
		text.startsWith("+/-") ||
		text.includes("# forces replacement")
	) {
		return "replace";
	}
	if (text.startsWith("+")) {
		return "add";
	}
	if (text.startsWith("-")) {
		return "remove";
	}
	if (text.startsWith("~")) {
		return "change";
	}
	if (text.startsWith("#")) {
		return "comment";
	}
	return "plain";
};

/**
 * The Apply or Destroy that ran a Plan that can no longer apply: it names the
 * Plan, a provisioner took it, and it has finished. Undefined while the builds
 * are unread.
 *
 * @param builds The first page of the foundation's builds, newest first
 */
export const planRunBy = (
	plan: FoundationBuild,
	builds: readonly FoundationBuild[] | undefined,
): FoundationBuild | undefined => {
	if (plan.plan_review?.can_apply) {
		return undefined;
	}
	return builds?.find(
		(other) =>
			other.plan_build_id === plan.id &&
			Boolean(other.job.worker_id) &&
			!isActiveFoundationBuild(other),
	);
};
