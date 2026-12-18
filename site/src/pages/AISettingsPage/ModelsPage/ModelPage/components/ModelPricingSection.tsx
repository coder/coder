import type { AIModelTokenPrices } from "#/api/typesGenerated";
import { formatMicrosPerMillionTokens } from "#/modules/aiModels/knownModels/catalog";
import { SettingsSection } from "#/pages/AISettingsPage/components/SettingsSection";
import { type ModelPricing, priceFields } from "../modelPricing";
import { ModelPriceForm, type ModelPriceFormProps } from "./ModelPriceForm";

/** Everything the price form needs except the current price. */
export type ModelPriceEditing = Omit<
	ModelPriceFormProps,
	"orgPrice" | "siteWidePrice" | "onUnsavedChangesChange"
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

	// The form keeps one place in the tree for every kind, so a refetch that
	// adds or removes the org price doesn't remount it and drop a draft.
	const orgPriceForm = priceEditing ? (
		<div className="flex flex-col gap-2">
			<h3 className="m-0 text-sm font-medium">Organization price</h3>
			{pricing.kind !== "organization" && (
				<p className="m-0 text-sm text-content-secondary">
					{pricing.kind === "siteWide"
						? "Set a price to use for this model in this organization instead of the site-wide price."
						: "Set a price to use for this model in this organization."}
				</p>
			)}
			<ModelPriceForm
				orgPrice={pricing.kind === "organization" ? pricing.price : null}
				siteWidePrice={
					pricing.kind === "organization"
						? pricing.siteWidePrice
						: pricing.kind === "siteWide"
							? pricing.price
							: null
				}
				{...priceEditing}
				onUnsavedChangesChange={onUnsavedChangesChange}
			/>
		</div>
	) : (
		pricing.kind === "organization" && (
			<PriceTable label="Organization price" price={pricing.price} />
		)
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
							? "Inherited site-wide price (custom)"
							: "Inherited site-wide price (default)"
					}
					price={pricing.price}
				/>
			)}
			{orgPriceForm}
			{pricing.kind === "organization" && (
				<>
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
					<dd className="m-0 text-sm font-medium">
						{formatMicrosPerMillionTokens(price[key])}
					</dd>
				</div>
			))}
		</dl>
	</div>
);
