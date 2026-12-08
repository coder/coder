import type { FormikContextType } from "formik";
import {
	ChevronDownIcon,
	ChevronRightIcon,
	EllipsisVerticalIcon,
	PlusIcon,
} from "lucide-react";
import { useState } from "react";
import { getVisibleProviderFields } from "#/api/chatModelOptions";
import { Button } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { FormField } from "#/components/FormField/FormField";
import { Separator } from "#/components/Separator/Separator";
import {
	GeneralModelConfigFields,
	ModelConfigFields,
	ReasoningEffortConfigFields,
} from "#/modules/aiModels/ModelConfigFields";
import { getFormHelpers } from "#/utils/formUtils";
import {
	CompressionThresholdField,
	ContextLimitField,
} from "./CoderAgentsConfigurationFields";
import {
	type ConfigurationValues,
	type CreateModelFormValues,
	inheritedDisplayName,
} from "./createModelFormLogic";
import { CollapsibleSection } from "./ModelFormFields";

type ConfigurationSubsectionProps = {
	title: string;
	description: string;
	children: React.ReactNode;
};

const ConfigurationSubsection: React.FC<ConfigurationSubsectionProps> = ({
	title,
	description,
	children,
}) => (
	<div>
		<h4 className="m-0 text-sm text-content-primary">{title}</h4>
		<p className="m-0 mb-3 text-xs text-content-secondary">{description}</p>
		{children}
	</div>
);

const cardHasErrors = (
	form: FormikContextType<CreateModelFormValues>,
	index: number,
	fieldErrors: Record<string, string>,
): boolean =>
	Object.keys(fieldErrors).length > 0 ||
	(form.submitCount > 0 && Boolean(form.errors.configurations?.[index]));

type CoderAgentsConfigurationCardProps = {
	form: FormikContextType<CreateModelFormValues>;
	configuration: ConfigurationValues;
	index: number;
	provider: string;
	fieldErrors: Record<string, string>;
	disabled: boolean;
	onRemove: () => void;
};

const CoderAgentsConfigurationCard: React.FC<
	CoderAgentsConfigurationCardProps
> = ({
	form,
	configuration,
	index,
	provider,
	fieldErrors,
	disabled,
	onRemove,
}) => {
	const [open, setOpen] = useState(true);
	const [advancedOpen, setAdvancedOpen] = useState(false);
	const getFieldHelpers = getFormHelpers(form);
	const prefix = `configurations[${index}].`;
	const inheritedName = inheritedDisplayName(form.values);
	const title =
		configuration.displayName.trim() || inheritedName || "New configuration";
	// Keep errors visible: a collapsed card or section would hide them.
	const hasErrors = cardHasErrors(form, index, fieldErrors);
	const isOpen = open || hasErrors;
	const hasProviderFields = getVisibleProviderFields(provider).length > 0;

	return (
		<Collapsible
			open={isOpen}
			onOpenChange={setOpen}
			className="rounded-lg border p-4"
		>
			<div className="flex items-center justify-between gap-2">
				<CollapsibleTrigger className="flex min-w-0 cursor-pointer items-center gap-2 bg-transparent p-0 text-sm text-content-primary">
					{isOpen ? (
						<ChevronDownIcon className="size-4 shrink-0 text-content-secondary" />
					) : (
						<ChevronRightIcon className="size-4 shrink-0 text-content-secondary" />
					)}
					<span className="truncate">{title}</span>
				</CollapsibleTrigger>
				<DropdownMenu>
					<DropdownMenuTrigger asChild>
						<Button
							size="icon"
							variant="subtle"
							type="button"
							aria-label={`Actions for ${title}`}
							disabled={disabled}
						>
							<EllipsisVerticalIcon />
						</Button>
					</DropdownMenuTrigger>
					<DropdownMenuContent align="end">
						<DropdownMenuItem onSelect={onRemove}>
							Remove configuration
						</DropdownMenuItem>
					</DropdownMenuContent>
				</DropdownMenu>
			</div>
			<CollapsibleContent>
				<div className="flex flex-col gap-4 pt-4 pl-6">
					<div className="grid items-start gap-4 sm:grid-cols-2">
						<FormField
							field={getFieldHelpers(`${prefix}displayName`)}
							label="Display name"
							description="Defaults to the model's display name if blank."
							descriptionPosition="below"
							placeholder={inheritedName || "Model name"}
							disabled={disabled}
						/>
						<ContextLimitField
							field={getFieldHelpers(`${prefix}contextLimit`)}
							disabled={disabled}
						/>
					</div>
					<Separator />
					<CollapsibleSection
						title="Advanced"
						description="Provider-specific behavior and low-level parameters. Most configurations leave these as is."
						open={advancedOpen || hasErrors}
						onOpenChange={setAdvancedOpen}
						className="p-0"
						contentClassName="flex flex-col gap-4 pt-3 pl-6"
					>
						{hasProviderFields && (
							<>
								<ConfigurationSubsection
									title="Provider configuration"
									description="Tune provider-specific behavior like reasoning, tool calling, and web search."
								>
									<ModelConfigFields
										provider={provider}
										form={form}
										fieldErrors={fieldErrors}
										disabled={disabled}
										namePrefix={prefix}
									>
										<ReasoningEffortConfigFields
											provider={provider}
											form={form}
											fieldErrors={fieldErrors}
											disabled={disabled}
											namePrefix={prefix}
										/>
									</ModelConfigFields>
								</ConfigurationSubsection>
								<Separator />
							</>
						)}
						<ConfigurationSubsection
							title="General"
							description="Low-level parameters like temperature and penalties. Rarely need changing."
						>
							<div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
								<GeneralModelConfigFields
									provider={provider}
									form={form}
									fieldErrors={fieldErrors}
									disabled={disabled}
									namePrefix={prefix}
								/>
								<CompressionThresholdField
									field={getFieldHelpers(`${prefix}compressionThreshold`)}
									disabled={disabled}
								/>
							</div>
						</ConfigurationSubsection>
					</CollapsibleSection>
				</div>
			</CollapsibleContent>
		</Collapsible>
	);
};

type CoderAgentsConfigurationListProps = {
	form: FormikContextType<CreateModelFormValues>;
	provider: string;
	fieldErrors: readonly Record<string, string>[];
	disabled: boolean;
	/** Hides "Add configuration" when the user can't create configurations. */
	canAdd: boolean;
	onAdd: () => void;
};

/** The Coder Agents configurations created with the model. */
export const CoderAgentsConfigurationList: React.FC<
	CoderAgentsConfigurationListProps
> = ({ form, provider, fieldErrors, disabled, canAdd, onAdd }) => {
	const { configurations } = form.values;
	return (
		<section className="flex flex-col gap-3">
			<div className="flex items-center justify-between gap-2">
				<h3 className="m-0 text-sm font-medium text-content-primary">
					Coder Agents configurations
				</h3>
				{canAdd && (
					<Button
						variant="outline"
						type="button"
						onClick={onAdd}
						disabled={disabled}
					>
						<PlusIcon />
						Add configuration
					</Button>
				)}
			</div>
			{configurations.length === 0 && (
				<p className="m-0 text-sm text-content-secondary">
					No Coder Agents configurations. This model won't be available in Coder
					Agents.
				</p>
			)}
			{configurations.map((configuration, index) => (
				<CoderAgentsConfigurationCard
					key={configuration.id}
					form={form}
					configuration={configuration}
					index={index}
					provider={provider}
					fieldErrors={fieldErrors[index]}
					disabled={disabled}
					onRemove={() =>
						void form.setFieldValue(
							"configurations",
							configurations.filter(({ id }) => id !== configuration.id),
						)
					}
				/>
			))}
		</section>
	);
};
