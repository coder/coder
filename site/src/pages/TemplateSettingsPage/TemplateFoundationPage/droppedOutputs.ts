import isEqual from "lodash/isEqual";
import type { FoundationOutput } from "#/api/typesGenerated";

/**
 * Returns the names of the outputs of current that next does not publish
 * under the same name, type and sensitivity, sorted by name.
 */
export const droppedOutputs = (
	current: readonly FoundationOutput[],
	next: readonly FoundationOutput[],
): string[] => {
	const published = new Map(next.map((output) => [output.name, output]));
	return current
		.filter((output) => {
			const replacement = published.get(output.name);
			return (
				replacement === undefined ||
				replacement.sensitive !== output.sensitive ||
				!isEqual(replacement.type, output.type)
			);
		})
		.map((output) => output.name)
		.toSorted();
};
