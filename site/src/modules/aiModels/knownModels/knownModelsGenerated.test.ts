import { describe, expect, it } from "vitest";
import knownModelsGenerated from "./knownModelsGenerated.json";

const providers = Object.entries(knownModelsGenerated);

describe("knownModelsGenerated", () => {
	it.each(providers)("validates every %s entry", (provider, models) => {
		expect(models.length).toBeGreaterThan(0);
		for (const model of models) {
			expect(model.provider).toBe(provider);
			expect(model.modelIdentifier).not.toBe("");
			expect(model.displayName).not.toBe("");

			const record = model as Record<string, unknown>;

			// Token limits and budgets must be strictly positive; costs may
			// legitimately be zero upstream (e.g. gpt-3.5-turbo cache_read).
			for (const field of [
				"contextLimit",
				"maxOutputTokens",
				"thinkingBudgetTokens",
			]) {
				const value = record[field];
				if (value !== undefined) {
					expect(value, `${model.modelIdentifier}.${field}`).toBeGreaterThan(0);
				}
			}
			for (const field of [
				"inputCost",
				"outputCost",
				"cacheReadCost",
				"cacheWriteCost",
			]) {
				const value = record[field];
				if (value !== undefined) {
					expect(
						value,
						`${model.modelIdentifier}.${field}`,
					).toBeGreaterThanOrEqual(0);
				}
			}
		}
	});
});
