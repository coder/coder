import isEqual from "lodash/isEqual";
import type { FoundationOutput } from "#/api/typesGenerated";

/**
 * Output values and Terraform types, such as `["list","string"]`, are JSON.
 * Strings read best unquoted.
 */
export const formatOutputValue = (value: unknown): string => {
	if (typeof value === "string") {
		return value;
	}
	return JSON.stringify(value) ?? "null";
};

type OutputChange<T> = {
	name: string;
	before: T;
	after: T;
};

/** How a template's outputs change when it switches foundations. */
type FoundationOutputsDiff = {
	/** Outputs only the target foundation publishes. */
	added: readonly FoundationOutput[];
	/** Outputs only the current foundation publishes. */
	removed: readonly FoundationOutput[];
	typeChanged: readonly OutputChange<unknown>[];
	sensitivityChanged: readonly OutputChange<boolean>[];
	/**
	 * Values that differ between outputs that are public in both foundations.
	 * The API omits sensitive values, so they are never compared.
	 */
	valueChanged: readonly OutputChange<unknown>[];
};

/**
 * Matches the current foundation's outputs with the target foundation's by
 * name. Outputs present in both are compared by type, sensitivity, and public
 * value.
 */
export const diffFoundationOutputs = (
	current: readonly FoundationOutput[],
	target: readonly FoundationOutput[],
): FoundationOutputsDiff => {
	const currentByName = new Map(current.map((output) => [output.name, output]));
	const targetNames = new Set(target.map((output) => output.name));
	const added: FoundationOutput[] = [];
	const typeChanged: OutputChange<unknown>[] = [];
	const sensitivityChanged: OutputChange<boolean>[] = [];
	const valueChanged: OutputChange<unknown>[] = [];

	for (const after of target) {
		const before = currentByName.get(after.name);
		if (!before) {
			added.push(after);
			continue;
		}
		if (!isEqual(before.type, after.type)) {
			typeChanged.push({
				name: after.name,
				before: before.type,
				after: after.type,
			});
		}
		if (before.sensitive !== after.sensitive) {
			sensitivityChanged.push({
				name: after.name,
				before: before.sensitive,
				after: after.sensitive,
			});
		}
		if (
			!before.sensitive &&
			!after.sensitive &&
			!isEqual(before.value, after.value)
		) {
			valueChanged.push({
				name: after.name,
				before: before.value,
				after: after.value,
			});
		}
	}

	return {
		added,
		removed: current.filter((output) => !targetNames.has(output.name)),
		typeChanged,
		sensitivityChanged,
		valueChanged,
	};
};

/**
 * Returns true when no output was added or removed, and none changed its type,
 * sensitivity, or public value.
 */
export const isOutputsDiffEmpty = (diff: FoundationOutputsDiff): boolean =>
	diff.added.length === 0 &&
	diff.removed.length === 0 &&
	diff.typeChanged.length === 0 &&
	diff.sensitivityChanged.length === 0 &&
	diff.valueChanged.length === 0;

/**
 * One side of an output change: a JSON value or Terraform type, or a status
 * for what has no value to show.
 */
export type OutputChangeCell =
	| { value: string }
	| { status: "Not published" | "Sensitive" | "Public" };

type OutputChangeRow = {
	name: string;
	change:
		| "Added"
		| "Removed"
		| "Type changed"
		| "Sensitivity changed"
		| "Value changed";
	current: OutputChangeCell;
	target: OutputChangeCell;
};

const outputValueCell = (output: FoundationOutput): OutputChangeCell =>
	output.sensitive
		? { status: "Sensitive" }
		: { value: formatOutputValue(output.value) };

const sensitivityCell = (sensitive: boolean): OutputChangeCell => ({
	status: sensitive ? "Sensitive" : "Public",
});

/**
 * Lists a diff's changes one per row, the ones most likely to break template
 * versions first. An output whose type and value both changed has two rows.
 */
export const outputChangeRows = (
	diff: FoundationOutputsDiff,
): OutputChangeRow[] => [
	...diff.removed.map(
		(output): OutputChangeRow => ({
			name: output.name,
			change: "Removed",
			current: outputValueCell(output),
			target: { status: "Not published" },
		}),
	),
	...diff.typeChanged.map(
		(change): OutputChangeRow => ({
			name: change.name,
			change: "Type changed",
			current: { value: formatOutputValue(change.before) },
			target: { value: formatOutputValue(change.after) },
		}),
	),
	...diff.sensitivityChanged.map(
		(change): OutputChangeRow => ({
			name: change.name,
			change: "Sensitivity changed",
			current: sensitivityCell(change.before),
			target: sensitivityCell(change.after),
		}),
	),
	...diff.added.map(
		(output): OutputChangeRow => ({
			name: output.name,
			change: "Added",
			current: { status: "Not published" },
			target: outputValueCell(output),
		}),
	),
	...diff.valueChanged.map(
		(change): OutputChangeRow => ({
			name: change.name,
			change: "Value changed",
			current: { value: formatOutputValue(change.before) },
			target: { value: formatOutputValue(change.after) },
		}),
	),
];

/** Shortens an output snapshot ID for display, the way Git shortens hashes. */
export const shortSnapshotId = (snapshotId: string): string =>
	snapshotId.slice(0, 8);
