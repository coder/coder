import type { AIModel } from "#/api/typesGenerated";
import { SettingsSection } from "#/pages/AISettingsPage/components/SettingsSection";
import { formatProviderLabel } from "#/utils/aiProviders";

type ModelDetailsSectionProps = {
	model: AIModel;
	organizationName: string;
};

/** Labels the provider by its type when it has no display name. */
export const ModelDetailsSection: React.FC<ModelDetailsSectionProps> = ({
	model,
	organizationName,
}) => (
	<SettingsSection
		title="Details"
		description="The provider and model identifier Coder sends requests to."
	>
		<dl className="m-0 grid grid-cols-1 gap-4 sm:grid-cols-3">
			<DetailItem
				label="Provider"
				value={
					model.provider.display_name.trim() ||
					formatProviderLabel(model.provider.type)
				}
			/>
			<DetailItem label="Model identifier" value={model.model} />
			<DetailItem label="Organization" value={organizationName} />
		</dl>
	</SettingsSection>
);

type DetailItemProps = {
	label: string;
	value: string;
};

const DetailItem: React.FC<DetailItemProps> = ({ label, value }) => (
	<div className="flex min-w-0 flex-col gap-1">
		<dt className="text-sm text-content-secondary">{label}</dt>
		<dd className="m-0 truncate text-sm font-medium" title={value}>
			{value}
		</dd>
	</div>
);
