import * as Yup from "yup";
import type {
	AIModel,
	AIModelPriceSource,
	AIModelTokenPrices,
} from "#/api/typesGenerated";
import { dollarsToMicros, MICROS_PER_DOLLAR } from "#/utils/currency";

/** Labels for each token price, in the order the page shows them. */
export const priceFields: ReadonlyArray<[string, keyof AIModelTokenPrices]> = [
	["Input", "input_price"],
	["Output", "output_price"],
	["Cache read", "cache_read_price"],
	["Cache write", "cache_write_price"],
];

/** Each token price as typed, in dollars per million tokens. Blank is unset. */
export type PriceInputs = Record<keyof AIModelTokenPrices, string>;

// Prices are stored in micro-dollars, so six decimals is the finest a price
// can be. Exponents and signs are rejected rather than parsed.
const dollarAmount = /^\d+(\.\d{1,6})?$/;

// Larger prices lose precision as micro-dollars in a JavaScript number.
const maxPriceDollars = Math.floor(Number.MAX_SAFE_INTEGER / MICROS_PER_DOLLAR);

/** Whether a price input holds a dollar amount that can be stored. */
export const isPriceInput = (value: string): boolean =>
	dollarAmount.test(value);

/** Validates price inputs. A blank input is valid. */
export const priceInputsSchema = Yup.object(
	Object.fromEntries(
		priceFields.map(([label, key]) => [
			key,
			Yup.string()
				.matches(dollarAmount, {
					message: `${label} price must be a dollar amount of zero or more, with up to six decimals.`,
					excludeEmptyString: true,
				})
				.test(
					"max",
					`${label} price must be at most $${maxPriceDollars.toLocaleString("en-US")}.`,
					(value) => !value || Number(value) <= maxPriceDollars,
				),
		]),
	),
);

const toDollars = (micros: number | null | undefined): string =>
	micros === null || micros === undefined
		? ""
		: String(micros / MICROS_PER_DOLLAR);

/** The inputs for a price. Without one, every input is blank. */
export const priceToInputs = (
	price: AIModelTokenPrices | null,
): PriceInputs => ({
	input_price: toDollars(price?.input_price),
	output_price: toDollars(price?.output_price),
	cache_read_price: toDollars(price?.cache_read_price),
	cache_write_price: toDollars(price?.cache_write_price),
});

const toMicros = (dollars: string): number | null =>
	dollars.trim() === "" ? null : dollarsToMicros(dollars);

/** The price the inputs hold. A blank input is an unset price. */
export const inputsToPrice = (values: PriceInputs): AIModelTokenPrices => ({
	input_price: toMicros(values.input_price),
	output_price: toMicros(values.output_price),
	cache_read_price: toMicros(values.cache_read_price),
	cache_write_price: toMicros(values.cache_write_price),
});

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
