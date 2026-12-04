import type { AIModelTokenPrices } from "#/api/typesGenerated";
import { formatPricePerMillionTokens } from "#/modules/aiModels/knownModels/catalog";
import { SettingsSection } from "#/pages/AISettingsPage/components/SettingsSection";
import { microsToDollars } from "#/utils/currency";
import type { ModelPricing } from "../modelPricing";

const priceFields: ReadonlyArray<[string, keyof AIModelTokenPrices]> = [
	["Input", "input_price"],
	["Output", "output_price"],
	["Cache read", "cache_read_price"],
	["Cache write", "cache_write_price"],
];

const formatPrice = (micros: number | null): string => {
	if (micros === null) {
		return "Not set";
	}
	const price = formatPricePerMillionTokens(microsToDollars(micros));
	return `${price.belowThreshold ? "<$" : "$"}${price.value}`;
};

type ModelPricingSectionProps = {
	pricing: ModelPricing;
};

/** Renders nothing when the provider is deleted or the model is retired. */
export const ModelPricingSection: React.FC<ModelPricingSectionProps> = ({
	pricing,
}) => {
	if (pricing.kind === "unavailable") {
		return null;
	}

	return (
		<SettingsSection
			title="Cost estimate"
			description="Prices in USD per million tokens."
		>
			{pricing.kind === "none" && (
				<p className="m-0 text-sm text-content-secondary">
					No price is set for this model, so its usage isn't costed.
				</p>
			)}
			{pricing.kind === "siteWide" && (
				<PriceTable
					label={
						pricing.source === "custom"
							? "Site-wide custom price"
							: "Site-wide default price"
					}
					price={pricing.price}
				/>
			)}
			{pricing.kind === "organization" && (
				<>
					<PriceTable label="Organization price" price={pricing.price} />
					<p className="m-0 text-sm text-content-secondary">
						The organization price is used as a whole. Prices it leaves unset
						aren't filled in from the site-wide price.
					</p>
					{pricing.siteWidePrice && (
						<PriceTable label="Site-wide price" price={pricing.siteWidePrice} />
					)}
				</>
			)}
		</SettingsSection>
	);
};

type PriceTableProps = {
	label: string;
	price: AIModelTokenPrices;
};

const PriceTable: React.FC<PriceTableProps> = ({ label, price }) => (
	<div className="flex flex-col gap-2">
		<h3 className="m-0 text-sm font-medium">{label}</h3>
		<dl className="m-0 grid grid-cols-2 gap-4 sm:grid-cols-4">
			{priceFields.map(([fieldLabel, key]) => (
				<div key={key} className="flex flex-col gap-1">
					<dt className="text-sm text-content-secondary">{fieldLabel}</dt>
					<dd className="m-0 text-sm font-medium">{formatPrice(price[key])}</dd>
				</div>
			))}
		</dl>
	</div>
);
