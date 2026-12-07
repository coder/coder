import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { formatReasoningEffort } from "#/modules/aiModels/helpers";
import {
	getReasoningEffortForModel,
	resolveReasoningEffort,
	saveReasoningEffortForModel,
} from "./reasoningEffort";

describe("reasoning effort storage", () => {
	beforeEach(() => {
		localStorage.clear();
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("stores the latest effort independently for each model", () => {
		saveReasoningEffortForModel("model-a", "high");
		saveReasoningEffortForModel("model-b", "medium");
		saveReasoningEffortForModel("model-a", "low");

		expect(getReasoningEffortForModel("model-a")).toBe("low");
		expect(getReasoningEffortForModel("model-b")).toBe("medium");
	});

	it("handles unavailable storage", () => {
		vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
			throw new DOMException("Storage unavailable", "SecurityError");
		});
		expect(getReasoningEffortForModel("model-a")).toBeUndefined();

		vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
			throw new DOMException("Storage full", "QuotaExceededError");
		});
		expect(() => saveReasoningEffortForModel("model-a", "high")).not.toThrow();
	});
});

describe("formatReasoningEffort", () => {
	it("formats xhigh", () => {
		expect(formatReasoningEffort("xhigh")).toBe("Xhigh");
	});
});

describe("resolveReasoningEffort", () => {
	const selectable = ["minimal", "low", "high", "xhigh"];

	it.each([
		["keeps a selectable level", "high", "high"],
		["moves a level in a gap up to the next selectable one", "medium", "high"],
		["moves a level above every selectable one to the highest", "max", "xhigh"],
		[
			"moves a level below every selectable one to the lowest",
			"none",
			"minimal",
		],
		["uses the default for a value that is not on the scale", " High ", "low"],
		["uses the default when no level is requested", undefined, "low"],
	])("%s", (_name, requested, want) => {
		expect(resolveReasoningEffort(requested, selectable, "low")).toBe(want);
	});

	it("returns no effort for a model without selectable levels", () => {
		expect(resolveReasoningEffort(undefined, [], "low")).toBeUndefined();
	});
});
