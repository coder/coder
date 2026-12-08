import { cn } from "cn";
import { CheckIcon, InfoIcon, ZapIcon } from "lucide-react";
import { useId, useState } from "react";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Button } from "#/components/Button/Button";
import {
	Command,
	CommandEmpty,
	CommandGroup,
	CommandInput,
	CommandItem,
	CommandList,
} from "#/components/Command/Command";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";
import { Slider } from "#/components/Slider/Slider";
import { Switch } from "#/components/Switch/Switch";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { formatReasoningEffort } from "#/modules/aiModels/helpers";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { formatProviderLabel as defaultFormatProviderLabel } from "#/utils/aiProviders";

export type ModelSelectorOption = {
	id: string;
	provider: string;
	providerId?: string;
	providerLabel?: string;
	providerIcon?: string;
	model: string;
	displayName: string;
	contextLimit?: number;
	reasoningEffortDefault?: string;
	reasoningEfforts?: readonly string[];
	fastModeAvailable?: boolean;
};

type ModelSelectorProps = {
	options: readonly ModelSelectorOption[];
	value: string | undefined;
	onValueChange: (value: string) => void;
	/**
	 * When set, the trigger's accessible name is this contextual label followed
	 * by the selected model's display name or the placeholder.
	 */
	triggerAriaLabel?: string;
	disabled?: boolean;
	placeholder?: string;
	/**
	 * When set, renders an option above the model list that selects the
	 * empty value, letting users unset the model without a separate
	 * clear control.
	 */
	unsetLabel?: string;
	emptyMessage?: string;
	formatProviderLabel?: (provider: string) => string;
	className?: string;
	dropdownSide?: "top" | "bottom" | "left" | "right";
	dropdownAlign?: "start" | "center" | "end";
	contentClassName?: string;
	onTriggerTouchStart?: () => void;
	enableMobileFullWidthDropdown?: boolean;
	reasoningEffort?: string;
	onReasoningEffortChange?: (value: string) => void;
	fastMode?: boolean;
	onFastModeChange?: (value: boolean) => void;
};

export const formatContextLimit = (tokens: number): string => {
	const roundedTokens = Math.round(tokens);
	if (roundedTokens < 1_000) {
		return `${roundedTokens}`;
	}
	const k = Math.round(tokens / 1_000);
	if (k < 1_000) {
		return `${k}K`;
	}
	const m = tokens / 1_000_000;
	return `${Number.isInteger(m) ? m : m.toFixed(1)}M`;
};

const getProviderLabel = (
	option: ModelSelectorOption,
	formatProviderLabel: (provider: string) => string,
) => option.providerLabel?.trim() || formatProviderLabel(option.provider);

const getSearchText = (option: ModelSelectorOption, providerLabel: string) =>
	[
		providerLabel,
		option.provider,
		option.displayName,
		option.model,
		option.contextLimit ? formatContextLimit(option.contextLimit) : "",
	]
		.join(" ")
		.toLowerCase();

export const ModelSelector: React.FC<ModelSelectorProps> = ({
	options,
	value,
	onValueChange,
	triggerAriaLabel,
	disabled = false,
	placeholder = "Select model",
	unsetLabel,
	emptyMessage = "No models found.",
	formatProviderLabel = defaultFormatProviderLabel,
	className,
	dropdownSide = "bottom",
	dropdownAlign = "start",
	contentClassName,
	onTriggerTouchStart,
	enableMobileFullWidthDropdown = false,
	reasoningEffort,
	onReasoningEffortChange,
	fastMode,
	onFastModeChange,
}) => {
	const [open, setOpen] = useState(false);
	const [search, setSearch] = useState("");
	const handleOpenChange = (nextOpen: boolean) => {
		if (!nextOpen) {
			setSearch("");
		}
		setOpen(nextOpen);
	};
	const selectedModel = options.find((option) => option.id === value);
	const triggerLabel = selectedModel?.displayName ?? placeholder;
	// With an unset option the selector stays usable even when no model
	// options exist, so a saved override can still be switched back.
	const isDisabled = disabled || (options.length === 0 && !unsetLabel);
	const contentId = useId();
	const query = search.trim().toLowerCase();
	const optionsByProvider = (() => {
		const grouped = new Map<string, ModelSelectorOption[]>();

		for (const option of options) {
			const providerLabel = getProviderLabel(option, formatProviderLabel);
			if (query && !getSearchText(option, providerLabel).includes(query)) {
				continue;
			}

			const groupKey = option.providerId?.trim() || option.provider;
			const providerOptions = grouped.get(groupKey);
			if (providerOptions) {
				providerOptions.push(option);
				continue;
			}
			grouped.set(groupKey, [option]);
		}

		return Array.from(grouped.entries());
	})();

	return (
		<Popover open={open} onOpenChange={handleOpenChange}>
			<PopoverTrigger asChild disabled={isDisabled}>
				<Button
					aria-label={[
						triggerAriaLabel,
						triggerLabel,
						selectedModel?.fastModeAvailable && fastMode
							? "fast mode on"
							: undefined,
					]
						.filter(Boolean)
						.join(", ")}
					aria-expanded={open}
					aria-controls={open ? contentId : undefined}
					disabled={isDisabled}
					role="combobox"
					type="button"
					variant="subtle"
					className={cn(
						"h-7 min-w-0 shrink justify-start gap-1 rounded-full bg-surface-secondary px-2 py-0.5 text-xs font-medium shadow-none transition-colors hover:bg-surface-tertiary hover:text-content-primary focus:ring-0 focus-visible:ring-2 focus-visible:ring-content-link [&>svg]:size-3.5! [&>svg]:p-0 [&>svg]:shrink-0 [&>svg]:transition hover:[&>svg]:text-content-primary [&>img]:size-3! [&>img]:p-0!",
						className,
					)}
					onTouchStart={onTriggerTouchStart}
				>
					<span className="flex min-w-0 items-center gap-1">
						{selectedModel && (
							<span
								className="flex shrink-0 items-center"
								data-testid="model-selector-trigger-icon"
							>
								<ProviderIcon
									provider={selectedModel.provider}
									icon={selectedModel.providerIcon}
									className="size-3 shrink-0"
								/>
							</span>
						)}
						<span className="truncate">{triggerLabel}</span>
						{selectedModel?.fastModeAvailable && fastMode && (
							<ZapIcon aria-hidden="true" className="size-3 shrink-0" />
						)}
					</span>
					<ChevronDownIcon open={open} />
				</Button>
			</PopoverTrigger>
			<PopoverContent
				id={contentId}
				side={dropdownSide}
				align={dropdownAlign}
				className={cn(
					enableMobileFullWidthDropdown &&
						"mobile-full-width-dropdown mobile-full-width-dropdown-above-composer",
					"w-72 overflow-hidden p-0",
					contentClassName,
				)}
				onOpenAutoFocus={(event) => {
					// On touch devices, auto-focusing the search input pops the
					// software keyboard as soon as the picker opens, hiding the
					// model list behind it. Only keep the WAI-ARIA combobox
					// focus-into-input behavior for fine pointers (keyboard and
					// mouse users on desktop).
					if (matchMedia("(pointer: coarse)").matches) {
						event.preventDefault();
					}
				}}
			>
				<Command
					shouldFilter={false}
					label="Search models"
					className="**:[[cmdk-input-wrapper]]:border-b **:[[cmdk-input-wrapper]]:px-3 **:[[cmdk-input-wrapper]]:py-2 [&_[cmdk-input-wrapper]>svg]:size-3.5"
				>
					<CommandInput
						value={search}
						onValueChange={setSearch}
						placeholder="Search..."
						className="h-auto py-0 text-xs font-normal leading-4.5 text-content-primary placeholder:text-content-secondary"
					/>
					<CommandList
						role="listbox"
						className={cn(
							"max-h-80 border-t-0",
							enableMobileFullWidthDropdown &&
								"mobile-full-width-dropdown-scroll-area",
						)}
					>
						<CommandEmpty className="py-3 text-xs font-normal leading-4.5 text-content-secondary">
							{emptyMessage}
						</CommandEmpty>
						{unsetLabel &&
							(!query || unsetLabel.toLowerCase().includes(query)) && (
								<CommandGroup className="p-1">
									<CommandItem
										value="__unset__"
										aria-selected={!value}
										onSelect={() => {
											onValueChange("");
											handleOpenChange(false);
										}}
										className={cn(
											"gap-2 px-2 py-1 font-medium text-content-secondary data-[selected=true]:bg-surface-tertiary",
											!value && "bg-surface-secondary",
										)}
									>
										<span className="min-w-0 truncate text-left text-xs leading-4.5 text-content-secondary">
											{unsetLabel}
										</span>
										<CheckIcon
											className={cn(
												"ml-auto size-4 shrink-0",
												value && "opacity-0",
											)}
										/>
									</CommandItem>
								</CommandGroup>
							)}
						{optionsByProvider.map(([providerKey, providerOptions], index) => {
							const firstOption = providerOptions[0];
							const providerLabel = getProviderLabel(
								firstOption,
								formatProviderLabel,
							);
							return (
								<CommandGroup
									key={providerKey}
									heading={
										<span className="flex items-center gap-1.5">
											<ProviderIcon
												provider={firstOption.provider}
												icon={firstOption.providerIcon}
												className="size-3.5"
											/>
											<span>{providerLabel}</span>
										</span>
									}
									className={cn(
										"p-1 **:[[cmdk-group-heading]]:px-2 **:[[cmdk-group-heading]]:py-1 **:[[cmdk-group-heading]]:text-xs **:[[cmdk-group-heading]]:font-semibold **:[[cmdk-group-heading]]:leading-4.5 **:[[cmdk-group-heading]]:text-content-secondary",
										index > 0 && "border-t",
									)}
								>
									{providerOptions.map((option) => (
										<ModelOptionItem
											key={option.id}
											option={option}
											isSelected={option.id === value}
											onSelect={() => {
												onValueChange(option.id);
												setSearch("");
												if (
													(!option.reasoningEfforts?.length ||
														!onReasoningEffortChange) &&
													!(option.fastModeAvailable && onFastModeChange)
												) {
													handleOpenChange(false);
												}
											}}
										/>
									))}
								</CommandGroup>
							);
						})}
					</CommandList>
				</Command>
				{selectedModel &&
					reasoningEffort !== undefined &&
					onReasoningEffortChange && (
						<ReasoningEffortRow
							option={selectedModel}
							value={reasoningEffort}
							onChange={onReasoningEffortChange}
						/>
					)}
				{selectedModel?.fastModeAvailable && onFastModeChange && (
					<FastModeRow value={fastMode ?? false} onChange={onFastModeChange} />
				)}
			</PopoverContent>
		</Popover>
	);
};

type FastModeRowProps = {
	value: boolean;
	onChange: (value: boolean) => void;
};

const FastModeRow: React.FC<FastModeRowProps> = ({ value, onChange }) => {
	const id = useId();
	return (
		<div className="flex items-center justify-between gap-3 border-t px-3 py-2">
			<label
				className="flex items-center gap-1.5 text-xs text-content-secondary"
				htmlFor={id}
			>
				<ZapIcon aria-hidden="true" className="size-3.5" />
				Fast
			</label>
			<Tooltip>
				<TooltipTrigger asChild>
					<Button
						variant="subtle"
						size="icon"
						aria-label="About fast mode"
						className="size-6 rounded-full p-0 [&>svg]:size-3! [&>svg]:p-0!"
					>
						<InfoIcon aria-hidden="true" />
					</Button>
				</TooltipTrigger>
				<TooltipContent side="top" className="max-w-60">
					Fast requests priority processing at higher cost. Off uses the
					configured tier.
				</TooltipContent>
			</Tooltip>
			<span className="ml-auto text-xs text-content-secondary">
				Higher cost
			</span>
			<Switch id={id} checked={value} onCheckedChange={onChange} />
		</div>
	);
};

type ReasoningEffortRowProps = {
	option: ModelSelectorOption;
	value: string;
	onChange: (value: string) => void;
};

// Effort row pinned below the model list. Lives outside the Command
// so it stays visible while the list scrolls and cmdk's arrow-key
// navigation does not capture the slider's keyboard interaction.
const ReasoningEffortRow: React.FC<ReasoningEffortRowProps> = ({
	option,
	value,
	onChange,
}) => {
	const selectableEfforts = option.reasoningEfforts ?? [];
	if (selectableEfforts.length === 0) {
		return null;
	}
	const valueIndex = selectableEfforts.indexOf(value);
	const effortIndex = valueIndex >= 0 ? valueIndex : 0;

	return (
		<div className="flex items-center gap-3 border-t px-3 py-2">
			<div className="flex shrink-0 items-center gap-1">
				<span className="text-xs leading-4.5 text-content-secondary">
					Effort
				</span>
				<Tooltip>
					<TooltipTrigger asChild>
						<button
							type="button"
							aria-label="About reasoning effort"
							className="inline-flex size-3 items-center justify-center rounded-sm border-none bg-transparent p-0 text-content-secondary outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
						>
							<InfoIcon aria-hidden="true" className="size-3" />
						</button>
					</TooltipTrigger>
					<TooltipContent side="top" className="max-w-60">
						Controls how much reasoning the model performs before responding.
						Higher effort can improve quality but is slower and costs more.
					</TooltipContent>
				</Tooltip>
			</div>
			<Slider
				aria-label="Reasoning effort"
				value={[effortIndex]}
				onValueChange={([index]) => {
					const nextEffort = selectableEfforts[index];
					if (nextEffort && nextEffort !== value) {
						onChange(nextEffort);
					}
				}}
				min={0}
				max={selectableEfforts.length - 1}
				step={1}
			/>
			{/* Rendering every label in one grid cell keeps this slot at the width
			    of the longest label, so the slider does not resize while dragging.
			    The badge itself hugs its text and sits at the right edge. */}
			<span className="grid shrink-0 justify-items-end">
				{selectableEfforts.map((effort, index) => (
					<span
						key={effort}
						className={cn(
							"[grid-area:1/1] rounded bg-surface-secondary px-1.5 py-0.5 text-xs font-medium leading-4.5 text-content-secondary",
							index !== effortIndex && "invisible",
						)}
					>
						{formatReasoningEffort(effort)}
					</span>
				))}
			</span>
		</div>
	);
};

type ModelOptionItemProps = {
	option: ModelSelectorOption;
	isSelected: boolean;
	onSelect: () => void;
};

const ModelOptionItem: React.FC<ModelOptionItemProps> = ({
	option,
	isSelected,
	onSelect,
}) => {
	return (
		<CommandItem
			value={option.id}
			aria-selected={isSelected}
			onSelect={onSelect}
			className={cn(
				"gap-2 px-2 py-1 font-medium text-content-secondary data-[selected=true]:bg-surface-tertiary",
				isSelected && "bg-surface-secondary",
			)}
		>
			<span className="min-w-0 truncate text-left text-xs leading-4.5 text-content-secondary">
				{option.displayName}
			</span>
			{option.contextLimit !== undefined && option.contextLimit > 0 && (
				<span className="shrink-0 truncate text-left text-xs leading-4.5 text-content-secondary">
					({formatContextLimit(option.contextLimit)})
				</span>
			)}
			<CheckIcon
				className={cn("ml-auto size-4 shrink-0", !isSelected && "opacity-0")}
			/>
		</CommandItem>
	);
};
