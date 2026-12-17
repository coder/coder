import {
	ChatModelReasoningEffortHigh,
	ChatModelReasoningEffortLow,
	ChatModelReasoningEffortMax,
	ChatModelReasoningEffortMedium,
	ChatModelReasoningEffortMinimal,
	ChatModelReasoningEffortNone,
	ChatModelReasoningEffortXHigh,
} from "#/api/typesGenerated";

// Coder's reasoning effort scale, lowest first. Mirrors
// codersdk.ChatModelReasoningEffortValues().
const reasoningEffortScale: readonly string[] = [
	ChatModelReasoningEffortNone,
	ChatModelReasoningEffortMinimal,
	ChatModelReasoningEffortLow,
	ChatModelReasoningEffortMedium,
	ChatModelReasoningEffortHigh,
	ChatModelReasoningEffortXHigh,
	ChatModelReasoningEffortMax,
];

const reasoningEffortStorageKeyPrefix = "agents.reasoning-effort.";

const reasoningEffortStorageKey = (modelID: string) =>
	`${reasoningEffortStorageKeyPrefix}${modelID}`;

/** Reads the persisted effort for a model, or undefined when none is stored or storage is unavailable. */
export const getReasoningEffortForModel = (
	modelID: string,
): string | undefined => {
	try {
		return (
			localStorage.getItem(reasoningEffortStorageKey(modelID)) ?? undefined
		);
	} catch {
		return undefined;
	}
};

/** Persists the effort for a model. Swallows storage errors (private mode, quota) so the caller's in-memory selection is unaffected. */
export const saveReasoningEffortForModel = (
	modelID: string,
	reasoningEffort: string,
): void => {
	try {
		localStorage.setItem(reasoningEffortStorageKey(modelID), reasoningEffort);
	} catch {
		// Keep the in-memory selection when storage is unavailable.
	}
};

/**
 * The effort a request runs at, by the server's ReasoningEfforts.Resolve
 * rule: a requested level on the scale moves to the lowest selectable level
 * at or above it, else the highest; any other request gets the default.
 */
export const resolveReasoningEffort = (
	requested: string | undefined,
	selectable: readonly string[] | undefined,
	defaultEffort: string | undefined,
): string | undefined => {
	if (!selectable?.length) {
		return undefined;
	}
	const rank = requested ? reasoningEffortScale.indexOf(requested) : -1;
	if (rank < 0) {
		return defaultEffort;
	}
	return (
		selectable.find((level) => reasoningEffortScale.indexOf(level) >= rank) ??
		selectable[selectable.length - 1]
	);
};
