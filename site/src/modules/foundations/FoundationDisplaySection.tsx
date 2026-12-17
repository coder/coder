import { FormFields, FormSection } from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { IconField } from "#/components/IconField/IconField";
import { Textarea } from "#/components/Textarea/Textarea";
import type { FormHelpers } from "#/utils/formUtils";

type FoundationDisplaySectionProps = {
	displayNameField: FormHelpers;
	/** Made with `foundationDescriptionMaxLength` as its `maxLength`. */
	descriptionField: FormHelpers;
	iconField: FormHelpers;
	disabled: boolean;
	onIconChange: (event: React.ChangeEvent<HTMLInputElement>) => void;
	onPickEmoji: (value: string) => void;
};

/** The display name, description and icon of a foundation's form. */
export const FoundationDisplaySection: React.FC<
	FoundationDisplaySectionProps
> = ({
	displayNameField,
	descriptionField,
	iconField,
	disabled,
	onIconChange,
	onPickEmoji,
}) => {
	return (
		<FormSection
			title="Display"
			description="A display name, description and icon for the foundation's pages."
		>
			<FormFields>
				<FormField
					field={displayNameField}
					label="Display name"
					disabled={disabled}
					className="w-full"
				/>
				<FormField
					field={descriptionField}
					label="Description"
					control={(controlProps) => (
						<Textarea
							{...controlProps}
							name={descriptionField.name}
							value={descriptionField.value ?? ""}
							onChange={descriptionField.onChange}
							onBlur={descriptionField.onBlur}
							disabled={disabled}
							rows={3}
						/>
					)}
				/>
				<IconField
					{...iconField}
					disabled={disabled}
					onChange={onIconChange}
					onPickEmoji={onPickEmoji}
				/>
			</FormFields>
		</FormSection>
	);
};
