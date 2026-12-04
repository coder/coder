import { describe, expect, it } from "vitest";
import {
	mockAIModel,
	mockAIModelOrgPrice,
	mockAIModelSiteWidePrice,
	mockAIModelWithSiteWidePrice,
} from "../testFixtures";
import { getModelPricing } from "./modelPricing";

describe("getModelPricing", () => {
	it("returns the org price with the site-wide price beside it", () => {
		expect(getModelPricing(mockAIModel)).toEqual({
			kind: "organization",
			price: mockAIModelOrgPrice,
			siteWidePrice: mockAIModelSiteWidePrice,
		});
	});

	it("returns the site-wide price and its source when there is no org price", () => {
		expect(getModelPricing(mockAIModelWithSiteWidePrice)).toEqual({
			kind: "siteWide",
			source: "custom",
			price: mockAIModelSiteWidePrice,
		});
	});

	it("treats a site-wide source without a site-wide price as unpriced", () => {
		expect(
			getModelPricing({
				...mockAIModelWithSiteWidePrice,
				site_wide_price: null,
			}),
		).toEqual({ kind: "none" });
	});

	it("ignores price_source when the provider is deleted", () => {
		expect(
			getModelPricing({
				...mockAIModel,
				provider: { ...mockAIModel.provider, deleted: true },
			}),
		).toEqual({ kind: "unavailable", reason: "providerDeleted" });
	});

	it("never prices a retired model, even with a site-wide price", () => {
		expect(
			getModelPricing({
				...mockAIModel,
				state: "retired",
				price_source: "default",
			}),
		).toEqual({ kind: "unavailable", reason: "retired" });
	});
});
