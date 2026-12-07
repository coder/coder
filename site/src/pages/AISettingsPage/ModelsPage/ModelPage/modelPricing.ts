import type {
	AIModel,
	AIModelPriceSource,
	AIModelTokenPrices,
} from "#/api/typesGenerated";

/** Labels for each token price, in the order the page shows them. */
export const priceFields: ReadonlyArray<[string, keyof AIModelTokenPrices]> = [
	["Input", "input_price"],
	["Output", "output_price"],
	["Cache read", "cache_read_price"],
	["Cache write", "cache_write_price"],
];

/**
 * "none" means no price is set; "unavailable" means no price can apply to the
 * model at all.
 */
export type ModelPricing =
	| {
			kind: "organization";
			price: AIModelTokenPrices;
			siteWidePrice: AIModelTokenPrices | null;
	  }
	| { kind: "siteWide"; source: AIModelPriceSource; price: AIModelTokenPrices }
	| { kind: "none" }
	| { kind: "unavailable"; reason: "providerDeleted" | "retired" };

/**
 * A deleted provider or a retired model has no price that applies, whatever
 * price_source reports.
 */
export const getModelPricing = (model: AIModel): ModelPricing => {
	if (model.provider.deleted) {
		return { kind: "unavailable", reason: "providerDeleted" };
	}
	if (model.state === "retired") {
		return { kind: "unavailable", reason: "retired" };
	}
	switch (model.price_source) {
		case "organization":
			return {
				kind: "organization",
				price: model.org_price,
				siteWidePrice: model.site_wide_price,
			};
		case "custom":
		case "default":
			return model.site_wide_price
				? {
						kind: "siteWide",
						source: model.price_source,
						price: model.site_wide_price,
					}
				: { kind: "none" };
		case "none":
			return { kind: "none" };
	}
};
