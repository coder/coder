import type {
	FoundationOutputChange,
	FoundationResourceChange,
} from "#/api/typesGenerated";
import { pluralize } from "#/utils/text";

/** How a Plan changes one resource. */
export type ResourceChangeKind =
	| "delete"
	| "replace"
	| "update"
	| "create"
	| "import"
	| "other";

/** The order resource change groups render in, destructive first. */
const resourceChangeKinds: readonly ResourceChangeKind[] = [
	"delete",
	"replace",
	"update",
	"create",
	"import",
	"other",
];

/**
 * Capitalized verbs for the resource change kinds, lowercased in change counts
 * such as "2 to delete".
 */
export const resourceChangeKindLabels: Record<ResourceChangeKind, string> = {
	delete: "Delete",
	replace: "Replace",
	update: "Update",
	create: "Create",
	import: "Import",
	other: "Other",
};

/**
 * Classifies a planned resource change. Terraform plans a replacement as a
 * delete and a create in either order, and plan summaries only keep a no-op
 * when it imports the resource.
 */
const getResourceChangeKind = (
	change: FoundationResourceChange,
): ResourceChangeKind => {
	const { actions } = change;
	if (actions.includes("delete")) {
		return actions.includes("create") ? "replace" : "delete";
	}
	if (actions.length === 1) {
		switch (actions[0]) {
			case "create":
				return "create";
			case "update":
				return "update";
			case "no-op":
				return "import";
		}
	}
	return "other";
};

/** Summarizes how many resources a group of changes affects. */
export const describeResourceChangeCount = (
	kind: ResourceChangeKind,
	count: number,
): string => {
	if (kind === "other") {
		return pluralize(count, "other change", "other changes");
	}
	return `${count.toLocaleString("en-US")} to ${resourceChangeKindLabels[kind].toLowerCase()}`;
};

/** Groups resource changes by kind, in the order the groups render. */
export const groupResourceChanges = (
	changes: readonly FoundationResourceChange[],
): { kind: ResourceChangeKind; changes: FoundationResourceChange[] }[] =>
	resourceChangeKinds
		.map((kind) => ({
			kind,
			changes: changes.filter(
				(change) => getResourceChangeKind(change) === kind,
			),
		}))
		.filter((group) => group.changes.length > 0);

/** How a Plan changes one root output. */
export type OutputChangeKind = "added" | "changed" | "removed" | "unchanged";

/**
 * Classifies a planned output change. A delete paired with a create changes
 * the output rather than removing or adding it, and a change without create,
 * update, or delete leaves it unchanged unless its type or sensitivity changes.
 */
export const getOutputChangeKind = (
	change: FoundationOutputChange,
): OutputChangeKind => {
	if (change.actions.includes("delete")) {
		return change.actions.includes("create") ? "changed" : "removed";
	}
	if (change.actions.includes("create")) {
		return "added";
	}
	if (
		change.actions.includes("update") ||
		change.type_changed ||
		change.sensitivity_changed
	) {
		return "changed";
	}
	return "unchanged";
};

/**
 * Whether a planned output change breaks the templates that read the output:
 * it removes the output or changes its type or sensitivity.
 */
export const isBreakingOutputChange = (
	change: FoundationOutputChange,
): boolean =>
	getOutputChangeKind(change) === "removed" ||
	change.type_changed ||
	change.sensitivity_changed;
