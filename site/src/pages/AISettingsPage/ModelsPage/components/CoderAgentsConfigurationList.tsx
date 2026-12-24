import type { FormikContextType } from "formik";
import {
	ChevronDownIcon,
	ChevronRightIcon,
	EllipsisVerticalIcon,
	PlusIcon,
} from "lucide-react";
import { useState } from "react";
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
import { getFormHelpers } from "#/utils/formUtils";
import {
	ConfigurationTuningSections,
	ContextLimitField,
	DisplayNameField,
} from "./CoderAgentsConfigurationFields";
import {
	type ConfigurationValues,
	type CreateModelFormValues,
	inheritedDisplayName,
} from "./createModelFormLogic";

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
	const [providerConfigOpen, setProviderConfigOpen] = useState(false);
	const [advancedOpen, setAdvancedOpen] = useState(false);
	const getFieldHelpers = getFormHelpers(form);
	const prefix = `configurations[${index}].`;
	const inheritedName = inheritedDisplayName(form.values);
	const title =
		configuration.displayName.trim() || inheritedName || "New configuration";
	// Keep errors visible: a collapsed card or section would hide them.
	const hasErrors = cardHasErrors(form, index, fieldErrors);
	const isOpen = open || hasErrors;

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
						<DisplayNameField
							field={getFieldHelpers(`${prefix}displayName`)}
							disabled={disabled}
							placeholder={inheritedName || "Model name"}
							description="Defaults to the model's display name if blank."
						/>
						<ContextLimitField
							field={getFieldHelpers(`${prefix}contextLimit`)}
							disabled={disabled}
						/>
					</div>
					<div className="overflow-hidden rounded-lg border">
						<ConfigurationTuningSections
							provider={provider}
							form={form}
							fieldErrors={fieldErrors}
							disabled={disabled}
							namePrefix={prefix}
							compressionThresholdField={getFieldHelpers(
								`${prefix}compressionThreshold`,
							)}
							showProviderConfig={providerConfigOpen || hasErrors}
							setShowProviderConfig={setProviderConfigOpen}
							showAdvanced={advancedOpen || hasErrors}
							setShowAdvanced={setAdvancedOpen}
						/>
					</div>
				</div>
			</CollapsibleContent>
		</Collapsible>
	);
};

type CoderAgentsConfigurationListProps = {
	form: FormikContextType<CreateModelFormValues>;
	/** The cards to show: the form's, or none when the user can't add any. */
	configurations: CreateModelFormValues["configurations"];
	provider: string;
	fieldErrors: readonly Record<string, string>[];
	disabled: boolean;
	/** When set, hides "Add configuration" and says why. */
	cannotAddReason?: string;
	onAdd: () => void;
};

/** The Coder Agents configurations created with the model. */
export const CoderAgentsConfigurationList: React.FC<
	CoderAgentsConfigurationListProps
> = ({
	form,
	configurations,
	provider,
	fieldErrors,
	disabled,
	cannotAddReason,
	onAdd,
}) => {
	return (
		<section className="flex flex-col gap-3">
			<div className="flex items-center justify-between gap-2">
				<h3 className="m-0 text-sm font-medium text-content-primary">
					Coder Agents configurations
				</h3>
				{!cannotAddReason && (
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
			{cannotAddReason && (
				<p className="m-0 text-sm text-content-secondary">{cannotAddReason}</p>
			)}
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
