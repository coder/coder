import { useCommandState } from "cmdk";
import { cn } from "cn";
import { CheckIcon, InfoIcon, StarIcon } from "lucide-react";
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
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { formatReasoningEffort } from "#/modules/aiModels/helpers";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { formatProviderLabel as defaultFormatProviderLabel } from "#/utils/aiProviders";
import { coarsePointerMediaQuery } from "#/utils/mobile";
import { isMac } from "#/utils/platform";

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
};

type ModelSelectorProps = Pick<
	React.ComponentProps<"button">,
	"id" | "aria-invalid" | "aria-describedby"
> & {
	options: readonly ModelSelectorOption[];
	value: string | undefined;
	onValueChange: (value: string) => void;
	/**
	 * When set, the trigger's accessible name is this contextual label followed
	 * by the selected model's display name or the placeholder.
	 */
	triggerAriaLabel?: string;
	onRetryFavorites?: () => void;
	/** When provided, enables the Favorites group and per-model stars. */
	favorites?: {
		ids: ReadonlySet<string>;
		onToggle: (id: string) => void;
	};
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

const favoritePrefix = "favorite:";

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

const groupModels = (
	options: readonly ModelSelectorOption[],
	query: string,
	formatProviderLabel: (provider: string) => string,
	favoriteIds?: ReadonlySet<string>,
) => {
	const favoriteOptions: ModelSelectorOption[] = [];
	const grouped = new Map<string, ModelSelectorOption[]>();
	for (const option of options) {
		const providerLabel = getProviderLabel(option, formatProviderLabel);
		if (query && !getSearchText(option, providerLabel).includes(query))
			continue;
		if (favoriteIds?.has(option.id)) favoriteOptions.push(option);
		const groupKey = option.providerId?.trim() || option.provider;
		const providerOptions = grouped.get(groupKey);
		if (providerOptions) providerOptions.push(option);
		else grouped.set(groupKey, [option]);
	}

	const groups = Array.from(grouped, ([key, items]) => ({
		key: `provider:${key}`,
		items,
	}));
	if (favoriteOptions.length)
		groups.unshift({ key: "favorites", items: favoriteOptions });
	return groups;
};

type ModelGroupHeadingProps = {
	firstOption?: ModelSelectorOption;
	formatProviderLabel: (provider: string) => string;
};

const ModelGroupHeading: React.FC<ModelGroupHeadingProps> = ({
	firstOption,
	formatProviderLabel,
}) => (
	<span className="flex items-center gap-1.5">
		{firstOption ? (
			<ProviderIcon
				provider={firstOption.provider}
				icon={firstOption.providerIcon}
				className="size-3.5"
			/>
		) : (
			<StarIcon aria-hidden className="size-3.5" />
		)}
		<span>
			{firstOption
				? getProviderLabel(firstOption, formatProviderLabel)
				: "Favorites"}
		</span>
	</span>
);

type ModelSearchInputProps = Pick<
	ModelSelectorProps,
	"value" | "onValueChange" | "favorites" | "options"
>;

const ModelSearchInput: React.FC<ModelSearchInputProps> = ({
	value,
	onValueChange,
	favorites,
	options,
}) => {
	const highlightedValue = useCommandState((state) => state.value);
	return (
		<CommandInput
			value={value}
			onValueChange={onValueChange}
			onKeyDown={(event) => {
				if (!favorites || !event.altKey || event.key !== "Enter") return;
				event.preventDefault();
				event.stopPropagation();
				const id = highlightedValue.startsWith(favoritePrefix)
					? highlightedValue.slice(favoritePrefix.length)
					: highlightedValue;
				if (options.some((option) => option.id === id)) favorites.onToggle(id);
			}}
			placeholder="Search..."
			className="h-auto py-0 text-xs font-normal leading-4.5 text-content-primary placeholder:text-content-secondary"
		/>
	);
};

export const ModelSelector: React.FC<ModelSelectorProps> = ({
	options,
	value,
	onValueChange,
	triggerAriaLabel,
	onRetryFavorites,
	favorites,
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
	...triggerProps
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
	const optionGroups = groupModels(
		options,
		query,
		formatProviderLabel,
		favorites?.ids,
	);

	return (
		<Popover open={open} onOpenChange={handleOpenChange}>
			<PopoverTrigger asChild disabled={isDisabled}>
				<Button
					{...triggerProps}
					aria-label={
						triggerAriaLabel
							? `${triggerAriaLabel}, ${triggerLabel}`
							: triggerLabel
					}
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
					<ModelSearchInput
						value={search}
						onValueChange={setSearch}
						favorites={favorites}
						options={options}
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
						{unsetLabel && unsetLabel.toLowerCase().includes(query) && (
							<CommandGroup className="p-1">
								<CommandItem
									value="__unset__"
									aria-selected={!value}
									aria-current={!value}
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
						{optionGroups.map(({ key, items }, index) => {
							const inFavoritesGroup = key === "favorites";
							const firstOption = inFavoritesGroup ? undefined : items[0];
							return (
								<CommandGroup
									key={key}
									heading={
										<ModelGroupHeading
											firstOption={firstOption}
											formatProviderLabel={formatProviderLabel}
										/>
									}
									className={cn(
										"p-1 **:[[cmdk-group-heading]]:px-2 **:[[cmdk-group-heading]]:py-1 **:[[cmdk-group-heading]]:text-xs **:[[cmdk-group-heading]]:font-semibold **:[[cmdk-group-heading]]:leading-4.5 **:[[cmdk-group-heading]]:text-content-secondary",
										index > 0 && "border-t",
									)}
								>
									{items.map((option) => (
										<ModelOptionItem
											key={option.id}
											option={option}
											isSelected={option.id === value}
											inFavoritesGroup={inFavoritesGroup}
											formatProviderLabel={formatProviderLabel}
											isFavorite={favorites?.ids.has(option.id) ?? false}
											onToggleFavorite={favorites?.onToggle}
											onSelect={() => {
												onValueChange(option.id);
												setSearch("");
												if (
													!option.reasoningEfforts?.length ||
													!onReasoningEffortChange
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
				<ModelSelectorFooter
					selectedModel={selectedModel}
					onRetryFavorites={onRetryFavorites}
					favorites={favorites}
					reasoningEffort={reasoningEffort}
					onReasoningEffortChange={onReasoningEffortChange}
				/>
			</PopoverContent>
		</Popover>
	);
};

type ModelSelectorFooterProps = Pick<
	ModelSelectorProps,
	| "favorites"
	| "onRetryFavorites"
	| "reasoningEffort"
	| "onReasoningEffortChange"
> & { selectedModel?: ModelSelectorOption };

const ModelSelectorFooter: React.FC<ModelSelectorFooterProps> = ({
	selectedModel,
	favorites,
	onRetryFavorites,
	reasoningEffort,
	onReasoningEffortChange,
}) => {
	const isTouch = useMediaQuery(coarsePointerMediaQuery);
	return (
		<>
			{/* Touch screen readers need a toggle outside the listbox without a keyboard shortcut. */}
			{isTouch && selectedModel && favorites && (
				<Button
					type="button"
					variant="subtle"
					className="w-full justify-start rounded-none border-t text-xs aria-pressed:text-content-primary [&>svg]:size-3.5 [&>svg]:p-0"
					aria-pressed={favorites.ids.has(selectedModel.id)}
					onClick={() => favorites.onToggle(selectedModel.id)}
				>
					<StarIcon
						aria-hidden
						className={cn(
							favorites.ids.has(selectedModel.id) && "fill-current",
						)}
					/>
					<span className="truncate">Favorite {selectedModel.displayName}</span>
				</Button>
			)}
			{onRetryFavorites && (
				<div className="flex items-center justify-between gap-2 border-t p-2 text-xs">
					<span role="alert">Could not load favorites.</span>
					<Button
						type="button"
						variant="subtle"
						size="sm"
						aria-label="Retry loading favorites"
						onClick={onRetryFavorites}
					>
						Retry
					</Button>
				</div>
			)}
			{selectedModel &&
				reasoningEffort !== undefined &&
				onReasoningEffortChange && (
					<ReasoningEffortRow
						option={selectedModel}
						value={reasoningEffort}
						onChange={onReasoningEffortChange}
					/>
				)}
		</>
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

type ModelOptionLabelProps = {
	option: ModelSelectorOption;
	isSelected: boolean;
	hasTrailingAction: boolean;
};

const ModelOptionLabel: React.FC<ModelOptionLabelProps> = ({
	option,
	isSelected,
	hasTrailingAction,
}) => (
	<>
		<span className="min-w-0 truncate text-left text-xs leading-4.5 text-content-secondary">
			{option.displayName}
		</span>
		{option.contextLimit !== undefined && option.contextLimit > 0 && (
			<span className="shrink-0 truncate text-left text-xs leading-4.5 text-content-secondary">
				({formatContextLimit(option.contextLimit)})
			</span>
		)}
		<CheckIcon
			aria-hidden
			className={cn(
				"size-4 shrink-0",
				!hasTrailingAction && "ml-auto",
				!isSelected && hasTrailingAction && "hidden",
				!isSelected && !hasTrailingAction && "opacity-0",
			)}
		/>
	</>
);

type ModelOptionItemProps = {
	option: ModelSelectorOption;
	isSelected: boolean;
	inFavoritesGroup: boolean;
	formatProviderLabel: (provider: string) => string;
	isFavorite: boolean;
	onToggleFavorite?: (id: string) => void;
	onSelect: () => void;
};

const ModelOptionItem: React.FC<ModelOptionItemProps> = ({
	option,
	isSelected,
	inFavoritesGroup,
	formatProviderLabel,
	isFavorite,
	onToggleFavorite,
	onSelect,
}) => {
	const providerLabel = inFavoritesGroup
		? getProviderLabel(option, formatProviderLabel)
		: undefined;
	const action = isFavorite ? "Remove from favorites" : "Add to favorites";
	return (
		<div className="group/model relative">
			<CommandItem
				value={inFavoritesGroup ? `${favoritePrefix}${option.id}` : option.id}
				aria-keyshortcuts={onToggleFavorite && "Alt+Enter"}
				aria-description={
					onToggleFavorite &&
					`${action} with ${isMac() ? "Option" : "Alt"}+Enter`
				}
				aria-selected={isSelected}
				aria-current={isSelected}
				onSelect={onSelect}
				className={cn(
					"gap-2 px-2 py-1 font-medium text-content-secondary data-[selected=true]:bg-surface-tertiary",
					isSelected && "bg-surface-secondary",
					onToggleFavorite && "peer pr-8",
				)}
			>
				<ModelOptionLabel
					option={option}
					isSelected={isSelected}
					hasTrailingAction={Boolean(onToggleFavorite)}
				/>
				{providerLabel && (
					<span
						className="min-w-0 truncate text-xs text-content-secondary"
						title={providerLabel}
					>
						{providerLabel}
					</span>
				)}
			</CommandItem>
			{onToggleFavorite && (
				<Tooltip>
					<TooltipTrigger asChild>
						<Button
							type="button"
							variant="subtle"
							size="icon"
							// The listbox exposes this action on the option via Alt+Enter.
							aria-hidden
							tabIndex={-1}
							aria-label={`${action}: ${option.displayName}`}
							className={cn(
								"absolute right-1 top-1/2 size-6 -translate-y-1/2 px-0 hover:bg-surface-quaternary [&>svg]:p-0",
								isFavorite
									? "text-content-primary"
									: "invisible group-hover/model:visible in-data-[highlight-source=keyboard]:peer-data-[selected=true]:visible pointer-coarse:visible",
							)}
							// Keep focus in the search input when toggling by pointer.
							onMouseDown={(event) => event.preventDefault()}
							onClick={() => onToggleFavorite(option.id)}
						>
							<StarIcon
								aria-hidden
								className={cn("size-[12px]!", isFavorite && "fill-current")}
							/>
						</Button>
					</TooltipTrigger>
					<TooltipContent>{action}</TooltipContent>
				</Tooltip>
			)}
		</div>
	);
};
