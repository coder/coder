import {
	deepGet,
	deepSet,
	type ModelFormValues,
} from "../modelConfigFormLogic";
import type { KnownModel } from "./types";

export type ApplyKnownModelDefaultsResult = {
	values: ModelFormValues;
	appliedFields: readonly string[];
};

export type ApplyKnownModelDefaultsParameters = {
	values: ModelFormValues;
	initialValues: ModelFormValues;
	provider: string;
	knownModel: KnownModel;
};

const thinkingBudgetTokensPathByProvider: Record<string, string> = {
	anthropic: "config.anthropic.thinking.budgetTokens",
};

const maybeApplyDefault = ({
	appliedFields,
	initialValues,
	nextValues,
	path,
	value,
	values,
}: {
	appliedFields: string[];
	initialValues: ModelFormValues;
	nextValues: ModelFormValues;
	path: string;
	value: string;
	values: ModelFormValues;
}): void => {
	const segments = path.split(".");
	if (deepGet(values, segments) !== deepGet(initialValues, segments)) {
		return;
	}

	deepSet(nextValues as Record<string, unknown>, segments, value);
	appliedFields.push(path);
};

// Writes Known Model defaults only to fields still at their initial value;
// never overrides user edits. Pure helper independent of Formik touched state.
export const applyKnownModelDefaults = ({
	values,
	initialValues,
	provider,
	knownModel,
}: ApplyKnownModelDefaultsParameters): ApplyKnownModelDefaultsResult => {
	if (provider.trim() === "" || knownModel.provider !== provider) {
		return { values, appliedFields: [] };
	}

	const nextValues = structuredClone(values);
	const appliedFields: string[] = [];

	maybeApplyDefault({
		appliedFields,
		initialValues,
		nextValues,
		path: "displayName",
		value: knownModel.displayName,
		values,
	});

	if (knownModel.contextLimit !== undefined) {
		maybeApplyDefault({
			appliedFields,
			initialValues,
			nextValues,
			path: "contextLimit",
			value: String(knownModel.contextLimit),
			values,
		});
	}

	if (knownModel.maxOutputTokens !== undefined) {
		maybeApplyDefault({
			appliedFields,
			initialValues,
			nextValues,
			path:
				provider === "openai"
					? "config.openai.maxCompletionTokens"
					: "config.maxOutputTokens",
			value: String(knownModel.maxOutputTokens),
			values,
		});
	}

	if (knownModel.reasoningEffort !== undefined) {
		// The catalog carries a single curated effort value. Write both
		// reasoning_effort bounds because the API requires default and max.
		for (const path of [
			"config.reasoningEffort.default",
			"config.reasoningEffort.max",
		]) {
			maybeApplyDefault({
				appliedFields,
				initialValues,
				nextValues,
				path,
				value: knownModel.reasoningEffort,
				values,
			});
		}
	}

	if (knownModel.thinkingBudgetTokens !== undefined) {
		const path = thinkingBudgetTokensPathByProvider[provider];
		if (path !== undefined) {
			maybeApplyDefault({
				appliedFields,
				initialValues,
				nextValues,
				path,
				value: String(knownModel.thinkingBudgetTokens),
				values,
			});
		}
	}

	return { values: nextValues, appliedFields };
};

type ReapplyKnownModelDefaultsResult = ApplyKnownModelDefaultsResult & {
	/** Every path the picks so far have written, mapped to its value. */
	appliedDefaults: Record<string, unknown>;
};

/**
 * Applies a known model's defaults after an earlier pick may already have
 * applied another model's. A path still holding an earlier default counts as
 * untouched, so the new default replaces it, or the initial value returns
 * when the new model has none. Paths the admin edited are kept.
 */
export const reapplyKnownModelDefaults = ({
	appliedDefaults,
	...parameters
}: ApplyKnownModelDefaultsParameters & {
	/** The `appliedDefaults` the previous pick returned. */
	appliedDefaults: Readonly<Record<string, unknown>>;
}): ReapplyKnownModelDefaultsResult => {
	const untouchedValues = structuredClone(parameters.initialValues);
	for (const [path, value] of Object.entries(appliedDefaults)) {
		const segments = path.split(".");
		if (deepGet(parameters.values, segments) === value) {
			deepSet(untouchedValues as Record<string, unknown>, segments, value);
		}
	}

	const result = applyKnownModelDefaults({
		...parameters,
		initialValues: untouchedValues,
	});
	const nextApplied: Record<string, unknown> = { ...appliedDefaults };
	const appliedFields = new Set(result.appliedFields);
	for (const [path, value] of Object.entries(appliedDefaults)) {
		const segments = path.split(".");
		if (appliedFields.has(path) || deepGet(result.values, segments) !== value) {
			continue;
		}
		const initialValue = deepGet(parameters.initialValues, segments);
		deepSet(result.values as Record<string, unknown>, segments, initialValue);
		nextApplied[path] = initialValue;
	}
	for (const path of result.appliedFields) {
		nextApplied[path] = deepGet(result.values, path.split("."));
	}
	return { ...result, appliedDefaults: nextApplied };
};
