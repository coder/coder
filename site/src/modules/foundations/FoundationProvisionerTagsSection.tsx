import { FormFields, FormSection } from "#/components/Form/Form";
import { ProvisionerTagsField } from "#/modules/provisioners/ProvisionerTagsField";
import type { FormHelpers } from "#/utils/formUtils";

const reservedTagKeys = ["scope", "owner"];

type FoundationProvisionerTagsSectionProps = {
	value: Record<string, string>;
	onChange: (tags: Record<string, string>) => void;
	/** Carries the API's error for the tags. */
	field: FormHelpers;
};

/** The provisioner tags of a foundation's form. */
export const FoundationProvisionerTagsSection: React.FC<
	FoundationProvisionerTagsSectionProps
> = ({ value, onChange, field }) => {
	return (
		<FormSection
			title="Provisioner tags"
			description="The tags select the provisioners that run the foundation's builds."
		>
			<FormFields>
				<ProvisionerTagsField
					value={value}
					onChange={onChange}
					refusedKeys={reservedTagKeys}
					refusedKeyMessage="A foundation can't set the scope or owner tag."
				/>
				{field.error && (
					<span className="text-xs text-content-destructive">
						{field.helperText}
					</span>
				)}
			</FormFields>
		</FormSection>
	);
};
