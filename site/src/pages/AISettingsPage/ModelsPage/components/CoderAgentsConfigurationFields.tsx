import { cn } from "cn";
import { InfoIcon } from "lucide-react";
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
	unitInputAddonClassName,
	unitInputGroupClassName,
	unitSuffixClassName,
} from "#/modules/aiModels/ModelConfigFields";
import type { FormHelpers } from "#/utils/formUtils";

type ConfigurationFieldProps = {
	field: FormHelpers;
	disabled: boolean;
};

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
export const CompressionThresholdField: React.FC<ConfigurationFieldProps> = ({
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
