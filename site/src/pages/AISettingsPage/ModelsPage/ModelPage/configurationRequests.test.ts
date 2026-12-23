import { describe, expect, it } from "vitest";
import { emptyModelConfigFormState } from "#/modules/aiModels/modelConfigFormLogic";
import { parseConfigurationValues } from "./configurationRequests";

describe("parseConfigurationValues", () => {
	it("trims the display name and parses the numbers and options", () => {
		expect(
			parseConfigurationValues("openai", {
				displayName: "  GPT  ",
				contextLimit: "200000",
				compressionThreshold: "70",
				config: {
					...emptyModelConfigFormState,
					temperature: "0.5",
					openai: {
						...(emptyModelConfigFormState.openai as Record<string, unknown>),
						textVerbosity: "low",
					},
				},
			}),
		).toEqual({
			displayName: "GPT",
			contextLimit: 200_000,
			compressionThreshold: 70,
			modelConfig: {
				temperature: 0.5,
				provider_options: { openai: { text_verbosity: "low" } },
			},
		});
	});

	it("returns undefined while a provider option is invalid", () => {
		expect(
			parseConfigurationValues("openai", {
				displayName: "",
				contextLimit: "200000",
				compressionThreshold: "",
				config: {
					...emptyModelConfigFormState,
					reasoningEffort: { default: "high", max: "low" },
				},
			}),
		).toBeUndefined();
	});
});
