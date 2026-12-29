import { cn } from "cn";
import { ChevronDownIcon, ChevronRightIcon, InfoIcon } from "lucide-react";
import { getVisibleProviderFields } from "#/api/chatModelOptions";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import { Input } from "#/components/Input/Input";
import {
	InputGroup,
	InputGroupAddon,
	InputGroupInput,
} from "#/components/InputGroup/InputGroup";
import { Label } from "#/components/Label/Label";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import {
	disabledControlClassName,
	GeneralModelConfigFields,
	ModelConfigFields,
	ReasoningEffortConfigFields,
	unitInputAddonClassName,
	unitInputGroupClassName,
	unitSuffixClassName,
} from "#/modules/aiModels/ModelConfigFields";
import type { ModelConfigFormBuildResult } from "#/modules/aiModels/modelConfigFormLogic";
import type { FormHelpers } from "#/utils/formUtils";

type ConfigurationFieldProps = {
	field: FormHelpers;
	disabled: boolean;
};

type DisplayNameFieldProps = ConfigurationFieldProps & {
	/** Shown when blank, usually the model identifier. */
	placeholder: string;
	markRequired?: boolean;
	/** Says what a blank name falls back to. */
	description?: string;
};

/** The optional display name of a Coder Agents configuration. */
export const DisplayNameField: React.FC<DisplayNameFieldProps> = ({
	field,
	disabled,
	placeholder,
	markRequired = false,
	description = "Friendly name. Defaults to identifier if blank.",
}) => (
	<div className="grid gap-1.5">
		<Label
			htmlFor={field.id}
			className="flex items-center gap-1 leading-6 text-content-primary"
		>
			Display name
			{markRequired && (
				<span className="text-xs font-bold text-content-destructive">*</span>
			)}
		</Label>
		{field.error ? (
			<p className="m-0 text-xs text-content-destructive">{field.helperText}</p>
		) : (
			<p className="m-0 text-xs text-content-secondary">{description}</p>
		)}
		<Input
			id={field.id}
			name={field.name}
			className="placeholder:text-content-disabled shadow-none"
			placeholder={placeholder}
			value={field.value}
			onChange={field.onChange}
			onBlur={field.onBlur}
			disabled={disabled}
			aria-invalid={field.error}
		/>
	</div>
);

/** The required context window size of a Coder Agents configuration. */
export const ContextLimitField: React.FC<ConfigurationFieldProps> = ({
	field,
	disabled,
}) => (
	<div className="grid gap-1.5">
		<Label
			htmlFor={field.id}
			className="flex items-center gap-1 leading-6 text-content-primary"
		>
			Context limit{" "}
			<span className="text-xs font-bold text-content-destructive">*</span>
		</Label>
		{field.error ? (
			<p className="m-0 text-xs text-content-destructive">{field.helperText}</p>
		) : (
			<p className="m-0 text-xs text-content-secondary">
				Max tokens in the context window.
			</p>
		)}
		<InputGroup
			className={cn(
				unitInputGroupClassName,
				field.error && "border-border-destructive",
			)}
		>
			<InputGroupInput
				id={field.id}
				name={field.name}
				className={cn(
					"min-w-0 placeholder:text-content-disabled",
					disabledControlClassName,
				)}
				placeholder="200000"
				value={field.value}
				onChange={field.onChange}
				onBlur={field.onBlur}
				disabled={disabled}
				aria-invalid={field.error}
			/>
			<InputGroupAddon align="inline-end" className={unitInputAddonClassName}>
				<span className={unitSuffixClassName}>Tokens</span>
			</InputGroupAddon>
		</InputGroup>
	</div>
);

/** The context percentage at which a Coder Agents configuration compresses. */
const CompressionThresholdField: React.FC<ConfigurationFieldProps> = ({
	field,
	disabled,
}) => (
	<div className="flex min-w-0 flex-col gap-1.5">
		<Label
			htmlFor={field.id}
			className="flex items-center gap-1 leading-6 text-content-primary"
		>
			Compression threshold
			<Tooltip>
				<TooltipTrigger asChild>
					<InfoIcon className="size-3 text-content-secondary" />
				</TooltipTrigger>
				<TooltipContent side="top" className="max-w-60">
					Percentage at which context is compressed.
				</TooltipContent>
			</Tooltip>
		</Label>
		<InputGroup
			className={cn(
				unitInputGroupClassName,
				field.error && "border-border-destructive",
			)}
		>
			<InputGroupInput
				id={field.id}
				name={field.name}
				className={disabledControlClassName}
				placeholder="70"
				value={field.value}
				onChange={field.onChange}
				onBlur={field.onBlur}
				disabled={disabled}
				aria-invalid={field.error}
			/>
			<InputGroupAddon align="inline-end" className={unitInputAddonClassName}>
				<span className={unitSuffixClassName}>%</span>
			</InputGroupAddon>
		</InputGroup>
		{field.error && (
			<p className="m-0 text-xs text-content-destructive">{field.helperText}</p>
		)}
	</div>
);

type CollapsibleSectionProps = {
	title: string;
	description: React.ReactNode;
	open: boolean;
	onOpenChange: (open: boolean) => void;
	className?: string;
	contentClassName?: string;
	children: React.ReactNode;
};

/**
 * A section of a model form whose title and description toggle its content.
 * The caller owns the open state.
 */
// fallow-ignore-next-line code-duplication -- the MCP server form's copy is styled differently, so sharing it would change one page
export const CollapsibleSection: React.FC<CollapsibleSectionProps> = ({
	title,
	description,
	open,
	onOpenChange,
	className,
	contentClassName,
	children,
}) => {
	return (
		<Collapsible
			open={open}
			onOpenChange={onOpenChange}
			className={cn("p-4", className)}
		>
			<CollapsibleTrigger className="flex w-full cursor-pointer items-start gap-2 bg-transparent p-0 text-left transition-colors hover:text-content-primary">
				{open ? (
					<ChevronDownIcon className="mt-1 size-4 shrink-0 text-content-secondary" />
				) : (
					<ChevronRightIcon className="mt-1 size-4 shrink-0 text-content-secondary" />
				)}
				<div>
					<h3 className="m-0 text-sm text-content-primary">{title}</h3>
					<p className="m-0 text-xs text-content-secondary">{description}</p>
				</div>
			</CollapsibleTrigger>
			<CollapsibleContent>
				<div className={contentClassName}>{children}</div>
			</CollapsibleContent>
		</Collapsible>
	);
};

type ConfigurationTuningSectionsProps = {
	provider: string;
	form: React.ComponentProps<typeof ModelConfigFields>["form"];
	fieldErrors: ModelConfigFormBuildResult["fieldErrors"];
	disabled: boolean;
	/** Path to the object that holds the fields, ending in a dot. */
	namePrefix?: string;
	compressionThresholdField: FormHelpers;
	showProviderConfig: boolean;
	setShowProviderConfig: (open: boolean) => void;
	showAdvanced: boolean;
	setShowAdvanced: (open: boolean) => void;
};

/**
 * The collapsible Provider configuration and Advanced sections of a Coder
 * Agents configuration. A section has a top border unless it is the first
 * child of its container.
 */
export const ConfigurationTuningSections: React.FC<
	ConfigurationTuningSectionsProps
> = ({
	provider,
	form,
	fieldErrors,
	disabled,
	namePrefix,
	compressionThresholdField,
	showProviderConfig,
	setShowProviderConfig,
	showAdvanced,
	setShowAdvanced,
}) => (
	<>
		{getVisibleProviderFields(provider).length > 0 && (
			<CollapsibleSection
				title="Provider configuration"
				description="Tune provider-specific behavior like reasoning, tool calling, and web search."
				open={showProviderConfig}
				onOpenChange={setShowProviderConfig}
				className="border-t first:border-t-0"
				contentClassName="pt-3 pl-6"
			>
				<ModelConfigFields
					provider={provider}
					form={form}
					fieldErrors={fieldErrors}
					disabled={disabled}
					namePrefix={namePrefix}
				>
					<ReasoningEffortConfigFields
						provider={provider}
						form={form}
						fieldErrors={fieldErrors}
						disabled={disabled}
						namePrefix={namePrefix}
					/>
				</ModelConfigFields>
			</CollapsibleSection>
		)}
		<CollapsibleSection
			title="Advanced"
			description="Low-level parameters like temperature and penalties. Rarely need changing."
			open={showAdvanced}
			onOpenChange={setShowAdvanced}
			className="border-t first:border-t-0"
			contentClassName="grid grid-cols-2 gap-3 pt-3 pl-6 sm:grid-cols-3"
		>
			<GeneralModelConfigFields
				provider={provider}
				form={form}
				fieldErrors={fieldErrors}
				disabled={disabled}
				namePrefix={namePrefix}
			/>
			<CompressionThresholdField
				field={compressionThresholdField}
				disabled={disabled}
			/>
		</CollapsibleSection>
	</>
);
