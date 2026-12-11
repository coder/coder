import type { AIModelTokenPrices } from "#/api/typesGenerated";
import { formatPricePerMillionTokens } from "#/modules/aiModels/knownModels/catalog";
import { SettingsSection } from "#/pages/AISettingsPage/components/SettingsSection";
import { microsToDollars } from "#/utils/currency";
import { type ModelPricing, priceFields } from "../modelPricing";
import { ModelPriceForm, type ModelPriceFormProps } from "./ModelPriceForm";

const formatPrice = (micros: number | null): string => {
	if (micros === null) {
		return "Not set";
	}
	const price = formatPricePerMillionTokens(microsToDollars(micros));
	return `${price.belowThreshold ? "<$" : "$"}${price.value}`;
};

/** Everything the price form needs except the current price. */
export type ModelPriceEditing = Omit<
	ModelPriceFormProps,
	"orgPrice" | "onUnsavedChangesChange"
>;

type ModelPricingSectionProps = {
	pricing: ModelPricing;
	/** Omitted when the user can't change the organization price. */
	priceEditing?: ModelPriceEditing;
	onUnsavedChangesChange: (hasUnsavedChanges: boolean) => void;
};

/** Renders nothing when the provider is deleted or the model is retired. */
export const ModelPricingSection: React.FC<ModelPricingSectionProps> = ({
	pricing,
	priceEditing,
	onUnsavedChangesChange,
}) => {
	if (pricing.kind === "unavailable") {
		return null;
	}

	const orgPriceForm = priceEditing && (
		<div className="flex flex-col gap-2">
			<h3 className="m-0 text-sm font-medium">Organization price</h3>
			{pricing.kind !== "organization" && (
				<p className="m-0 text-sm text-content-secondary">
					Set a price to use for this model in this organization instead of the
					site-wide price.
				</p>
			)}
			<ModelPriceForm
				orgPrice={pricing.kind === "organization" ? pricing.price : null}
				{...priceEditing}
				onUnsavedChangesChange={onUnsavedChangesChange}
			/>
		</div>
	);

	return (
		<SettingsSection
			title="Cost estimate"
			description="Prices in USD per million tokens."
		>
			{pricing.kind === "none" && (
				<p className="m-0 text-sm text-content-secondary">
					No price is set for this model.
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
					{orgPriceForm || (
						<PriceTable label="Organization price" price={pricing.price} />
					)}
					<p className="m-0 text-sm text-content-secondary">
						The organization price is used as a whole. Prices it leaves unset
						aren't filled in from the site-wide price.
					</p>
					{pricing.siteWidePrice && (
						<PriceTable label="Site-wide price" price={pricing.siteWidePrice} />
					)}
				</>
			)}
			{pricing.kind !== "organization" && orgPriceForm}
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
