import { cn } from "cn";
import {
	CheckIcon,
	ChevronRightIcon,
	ListFilterIcon,
	SearchIcon,
	XIcon,
} from "lucide-react";
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "react-query";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { menuMaxHeightClassName } from "#/components/DropdownMenu/menuClasses";
import { ListFilterActiveIcon } from "#/components/Icons/ListFilterActiveIcon";
import {
	InputGroup,
	InputGroupAddon,
	InputGroupButton,
	InputGroupInput,
} from "#/components/InputGroup/InputGroup";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { Spinner } from "#/components/Spinner/Spinner";
import { Switch, SwitchIndicator } from "#/components/Switch/Switch";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useDebouncedValue } from "#/hooks/debounce";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { passwordManagerIgnoreProps } from "#/utils/formUtils";
import {
	coarsePointerMediaQuery,
	mobileViewportMediaQuery,
} from "#/utils/mobile";
import { isMac } from "#/utils/platform";
import { chipDisplay, chipToken, optionToken } from "./filterQuery";
import {
	chipRowItemHeightClassName,
	FilterComboboxChip,
	FilterComboboxChips,
	FilterComboboxChipsInput,
	FilterComboboxContent,
	FilterComboboxFlyoutContent,
	FilterComboboxFlyoutRoot,
	FilterComboboxGroup,
	FilterComboboxInputGroup,
	FilterComboboxItem,
	FilterComboboxLabel,
	FilterComboboxList,
	FilterComboboxRoot,
	FilterComboboxStatus,
	isListNavigationKey,
} from "./primitives";
import { filterComboboxOptions, SEARCH_DEBOUNCE_MS } from "./queries";
import type { FilterCategory, FilterOption } from "./types";
import {
	optionsEmptyText,
	optionsLoadErrorMessage,
	optionsLoadingMessage,
	optionsStatusMessage,
	SCOPE_TOGGLE_ROW_VALUE,
	SUGGESTIONS_ERROR_MESSAGE,
	shownOptions,
	useFilterCombobox,
} from "./useFilterCombobox";

/**
 * Delay before hovering another category swaps an open flyout, so a diagonal
 * move into the current flyout does not switch panels.
 */
export const CATEGORY_HOVER_DELAY_MS = 300;

/**
 * Chip count at which Clear all appears. Fewer chips are quick to remove one
 * at a time.
 */
const CLEAR_ALL_MIN_CHIPS = 3;

const labelOnlyChipClassName =
	"text-content-primary **:data-[slot=combobox-chip-remove]:text-content-secondary";

// While the menu is open on mobile the field leaves the page flow and pins
// below the navbar, so the software keyboard cannot squeeze the dropdown.
// `top-20` is the 72px navbar plus an 8px gap.
const mobileOverlayClassName =
	"fixed inset-x-6 top-20 z-30 w-auto bg-surface-primary";

type FilterComboboxProps = Readonly<{
	value: string;
	onChange: (query: string) => void;
	/** An empty list renders a plain search textbox without a popup. */
	categories: readonly FilterCategory[];
	placeholder?: string;
	className?: string;
	/**
	 * Error to surface below the input (e.g. the server rejected the filter
	 * query). When set, the input is marked invalid and linked to the message.
	 */
	errorMessage?: string;
}>;

/**
 * Filter input that renders a plain search textbox when no categories exist.
 * Otherwise, applied filters are chips and a cmdk menu offers categories
 * as pointer flyouts or keyboard and mobile drill-ins, inline options, and
 * cross-category value suggestions. State lives in `useFilterCombobox`.
 */
export function FilterCombobox({
	value,
	onChange,
	categories,
	placeholder = "Search and filter…",
	className,
	errorMessage,
}: FilterComboboxProps) {
	const {
		open,
		inputValue,
		typedFreeText,
		activeCategoryKey,
		activeCategory,
		activeOptions,
		activeOptionsLoading,
		activeOptionsError,
		activeOptionsEmptyText,
		statusMessage,
		menuCategories,
		listedCategories,
		categoriesNarrowedByText,
		scopeMatchKey,
		categoryPlaceholderCount,
		autoHighlight,
		unfilteredOptionsByKey,
		unfilteredOptionsErroredKeys,
		valueSuggestions,
		inlineSections,
		chipValues,
		chipHighlight,
		chipRemoval,
		isChipHighlighted,
		isOptionSelected,
		highlightRef,
		scopeState,
		scopePillCategoryKey,
		showsOwnQueryKey,
		optionTokenFor,
		typeaheadError,
		actions,
	} = useFilterCombobox({
		value,
		onChange,
		categories,
	});
	const { setInputRef } = actions;

	const errorId = useId();
	const descriptionId = useId();
	const invalid = errorMessage !== undefined;
	const isCoarsePointer = useMediaQuery(coarsePointerMediaQuery);
	const isMobile = useMediaQuery(mobileViewportMediaQuery);
	const mobileOverlay = isMobile && open;
	// Category shown in the pointer flyout. Distinct from `activeCategoryKey`,
	// which is the committed drill-in state shared with keyboard navigation.
	// Reset whenever the menu opens or closes so a dismissed flyout does not
	// reappear next time, and when its category leaves the menu.
	const [flyout, setFlyout] = useState<{
		categoryKey: string | null;
		openAtReset: boolean;
	}>({ categoryKey: null, openAtReset: open });
	// Reads menuCategories, not listedCategories: typed text removes a row only
	// from listedCategories, and its flyout must return when the text is
	// deleted.
	if (
		flyout.openAtReset !== open ||
		(flyout.categoryKey !== null &&
			!menuCategories.some((category) => category.key === flyout.categoryKey))
	) {
		setFlyout({ categoryKey: null, openAtReset: open });
	}
	const flyoutCategoryKey = flyout.categoryKey;
	const setFlyoutCategoryKey = (categoryKey: string | null) =>
		setFlyout({ categoryKey, openAtReset: open });
	// Only category rows are tracked, so option highlights do not re-render the
	// lists. `null`: another row is highlighted. `undefined`: none is.
	const [highlightedCategoryKey, setHighlightedCategoryKey] = useState<
		string | null | undefined
	>(undefined);
	const scopeMatchShown =
		!isCoarsePointer &&
		scopeMatchKey !== null &&
		(highlightedCategoryKey === scopeMatchKey ||
			highlightedCategoryKey === undefined);
	const shownFlyoutKey = categoriesNarrowedByText
		? scopeMatchShown
			? scopeMatchKey
			: null
		: flyoutCategoryKey;
	const categoryRows = useRef(new Map<string, HTMLDivElement>());
	const hoverTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
	const cancelHoverSwitch = () => {
		if (hoverTimeoutRef.current !== null) {
			clearTimeout(hoverTimeoutRef.current);
			hoverTimeoutRef.current = null;
		}
	};
	useEffect(() => cancelHoverSwitch, []);
	const updateFlyoutCategory = (
		categoryKey: string | null,
		immediate = false,
	) => {
		cancelHoverSwitch();
		if (
			categoryKey === null ||
			immediate ||
			flyoutCategoryKey === null ||
			flyoutCategoryKey === categoryKey
		) {
			setFlyoutCategoryKey(categoryKey);
			return;
		}
		hoverTimeoutRef.current = setTimeout(() => {
			setFlyoutCategoryKey(categoryKey);
			hoverTimeoutRef.current = null;
		}, CATEGORY_HOVER_DELAY_MS);
	};
	const registerCategoryRow = (key: string, element: HTMLDivElement | null) => {
		if (!element) {
			return;
		}
		categoryRows.current.set(key, element);
		return () => {
			categoryRows.current.delete(key);
		};
	};
	// Side panels align with the row that opened them. Measured after commit so
	// keyboard-entered categories line up too, not only pointer-hovered ones.
	const panelCategoryKey = activeCategoryKey ?? shownFlyoutKey;
	const [panelOffset, setPanelOffset] = useState(0);
	useLayoutEffect(() => {
		const row =
			panelCategoryKey === null
				? undefined
				: categoryRows.current.get(panelCategoryKey);
		// The main menu scrolls, so the row's position is measured within its
		// visible area.
		const scrollTop =
			row?.closest<HTMLElement>('[data-slot="filter-main-panel"]')?.scrollTop ??
			0;
		setPanelOffset(row ? Math.max(0, row.offsetTop - scrollTop) : 0);
	}, [panelCategoryKey]);
	// The flyout follows cmdk's highlight, which pointer and keyboard both move.
	// A highlight never opens a closed flyout.
	const handleHighlightedValueChange = (
		highlighted: string,
		previous: string,
	) => {
		actions.onHighlightedValueChange(highlighted, previous);
		// While typed text turns `autoHighlight` off, cmdk's pick arrives as "".
		// It must not close a flyout the text only hides, such as Owner's while
		// `own` is typed, so the flyout returns when the text is deleted.
		if (highlighted === "") {
			setHighlightedCategoryKey(undefined);
			return;
		}
		const isCategoryRow = listedCategories.some(
			(category) => category.key === highlighted,
		);
		setHighlightedCategoryKey(isCategoryRow ? highlighted : null);
		if (flyoutCategoryKey === null || highlighted === flyoutCategoryKey) {
			return;
		}
		updateFlyoutCategory(isCategoryRow ? highlighted : null);
	};
	const flyoutOptions = useFlyoutOptions(
		activeCategoryKey === null && !isMobile
			? listedCategories.find((category) => category.key === shownFlyoutKey)
			: undefined,
		unfilteredOptionsByKey,
		unfilteredOptionsErroredKeys,
		actions.retryUnfilteredOptions,
	);
	// Toggling clears the text that matched the scope phrase, so pin the flyout.
	const toggleFlyoutScope = (categoryKey: string) => {
		setFlyoutCategoryKey(categoryKey);
		actions.toggleScope(categoryKey, { clearCategorySearch: true });
	};
	// How a chip renders: its category, scope pill, and display text.
	const describeChip = (token: string) => {
		const display = chipDisplay(
			token,
			showsOwnQueryKey(token) ? [] : categories,
		);
		const category = categories.find((entry) => entry.key === display.key);
		const pillToggle =
			category && scopePillCategoryKey(token) === category.key
				? category.scopeToggle
				: undefined;
		const labelOnly = category?.chipLabelOnly === true;
		const labelOption =
			labelOnly && category
				? unfilteredOptionsByKey
						.get(category.key)
						?.find((option) => optionToken(category.key, option) === token)
				: undefined;
		// Applied tokens read as query syntax, so they are always lowercase even
		// when the menu shows a display label.
		const prefix = (labelOnly ? "" : display.key).toLowerCase();
		const value = (
			labelOption?.appliedLabel ??
			labelOption?.label ??
			display.value
		).toLowerCase();
		const displayText = prefix ? chipToken(prefix, value) : value;
		return { category, pillToggle, labelOnly, prefix, value, displayText };
	};
	// A removed pill's chip no longer widens, so its label comes from the
	// category rather than `pillToggle`.
	const chipPartText = (token: string, pill: boolean) => {
		const { category, displayText } = describeChip(token);
		const pillLabel = category?.scopeToggle?.pillLabel;
		return pill && pillLabel ? `${pillLabel} on ${displayText}` : displayText;
	};
	const chipAnnouncement = () => {
		if (chipHighlight?.kind === "all") {
			return chipValues.length === 1
				? // sentence-case-expect: Backspace is a key name.
					"1 filter selected. Press Backspace to remove it."
				: // sentence-case-expect: Backspace is a key name.
					`All ${chipValues.length} filters selected. Press Backspace to clear them.`;
		}
		if (chipHighlight?.kind === "part") {
			// sentence-case-expect: Backspace is a key name.
			return `${chipPartText(chipHighlight.token, chipHighlight.pill)} selected. Press Backspace to remove it.`;
		}
		if (chipRemoval?.kind === "cleared") {
			return "All filters cleared.";
		}
		if (chipRemoval?.kind === "removed") {
			return `Removed ${chipPartText(chipRemoval.token, chipRemoval.pill)}.`;
		}
		return "";
	};
	// Chips and their scope pills, as the arrow keys step through them.
	const appliedFilters = chipValues.flatMap((token) =>
		describeChip(token).pillToggle
			? [chipPartText(token, false), chipPartText(token, true)]
			: [chipPartText(token, false)],
	);
	const selectAllKey = isMac() ? "Command" : "Control";
	// Inside a category Backspace leaves it, so the keys are not described.
	const keyHint = activeCategory
		? undefined
		: `With the search empty, press Backspace to select the last filter, then Backspace again to remove it. Press ${selectAllKey} A, then Backspace, to clear all filters.`;
	// Chips are out of the Tab order, so the input's description lists them
	// (#29962).
	const inputDescription =
		appliedFilters.length === 0
			? undefined
			: [`Filters applied: ${appliedFilters.join(", ")}.`, keyHint]
					.filter(Boolean)
					.join(" ");
	// The hook announces its own states; the flyout is view state, so its
	// state joins the announcement here. Menu states are announced only while
	// it is open.
	const liveRegionMessage = [
		chipAnnouncement(),
		open && flyoutOptions?.statusMessage,
		open && statusMessage,
	]
		.filter(Boolean)
		.join(" ");
	const selectFlyoutOption = (token: string) => {
		actions.toggleCategoryOption(token);
		updateFlyoutCategory(null);
		actions.focusInput();
	};
	const selectCategory = (categoryKey: string) => {
		updateFlyoutCategory(null);
		actions.selectCategory(categoryKey);
	};

	const errorContent = invalid && (
		<span
			id={errorId}
			role="alert"
			className="text-sm text-content-destructive"
		>
			{errorMessage}
		</span>
	);

	if (categories.length === 0) {
		return (
			<>
				<InputGroup className={className}>
					<InputGroupAddon className="h-9.5 self-start px-2">
						<SearchIcon aria-hidden className="size-icon-sm" />
					</InputGroupAddon>
					<InputGroupInput
						{...passwordManagerIgnoreProps}
						ref={setInputRef}
						className="h-9.5 pr-2 text-sm font-medium text-content-primary focus:placeholder:text-transparent"
						aria-label={placeholder}
						aria-invalid={invalid || undefined}
						aria-errormessage={invalid ? errorId : undefined}
						placeholder={placeholder}
						value={inputValue}
						onBlur={actions.dismiss}
						onKeyDown={actions.onInputKeyDown}
						onChange={(event) =>
							actions.onInputValueChange(event.currentTarget.value)
						}
					/>
					{inputValue !== "" && (
						<InputGroupAddon align="inline-end">
							<Tooltip>
								<TooltipTrigger asChild>
									<InputGroupButton
										type="button"
										size="icon"
										onMouseDown={(event) => event.preventDefault()}
										onClick={(event) => {
											const hadFocus =
												document.activeElement === event.currentTarget;
											actions.clearAll();
											if (hadFocus) {
												actions.focusInput();
											}
										}}
									>
										<XIcon aria-hidden />
										<span className="sr-only">Clear search</span>
									</InputGroupButton>
								</TooltipTrigger>
								<TooltipContent align="end" sideOffset={8} alignOffset={-8}>
									Clear search
								</TooltipContent>
							</Tooltip>
						</InputGroupAddon>
					)}
				</InputGroup>
				{errorContent}
			</>
		);
	}

	const mainPanelEmpty =
		listedCategories.length === 0 &&
		categoryPlaceholderCount === 0 &&
		valueSuggestions.length === 0 &&
		inlineSections.length === 0 &&
		!typeaheadError;

	const mainPanelProps = {
		listedCategories,
		categoryPlaceholderCount,
		valueSuggestions,
		inlineSections,
		typeaheadError,
		registerCategoryRow,
		onSelectCategory: selectCategory,
		onOpenFlyout: updateFlyoutCategory,
		onToggleInlineOption: actions.toggleInlineOption,
		onSelectSuggestion: actions.toggleValueSuggestion,
		onRetry: actions.retryTypeahead,
		onRetryInlineOptions: actions.retryUnfilteredOptions,
	};
	const categoryOptionsList =
		activeCategoryKey === null ? undefined : (
			<CategoryOptionsList
				embedded={isMobile}
				offset={panelOffset}
				category={activeCategory}
				options={activeOptions}
				optionsLoading={activeOptionsLoading}
				optionsError={activeOptionsError}
				emptyMessage={activeOptionsEmptyText}
				unfilteredOptionCount={
					unfilteredOptionsByKey.get(activeCategoryKey)?.length
				}
				isOptionSelected={isOptionSelected}
				optionTokenFor={(option) => optionTokenFor(activeCategoryKey, option)}
				scope={scopeState(activeCategoryKey)}
				onToggleScope={actions.toggleScope}
				searchValue={inputValue}
				onSearchChange={actions.onInputValueChange}
				onRetry={actions.retryActiveOptions}
				onSelectOption={(token) => {
					actions.toggleCategoryOption(token);
					// The search field or a clicked row may hold focus and unmount
					// with the list. On mobile, refocusing would reopen the keyboard.
					if (!isMobile) {
						actions.focusInput();
					}
				}}
			/>
		);

	return (
		<>
			<FilterComboboxRoot
				open={open}
				autoHighlight={autoHighlight}
				// With no options listed, the scope row would be the first row cmdk
				// highlights, and Enter would toggle it instead of committing typed
				// text.
				navigationOnlyValue={SCOPE_TOGGLE_ROW_VALUE}
				onDismiss={actions.dismiss}
				onRemoveValue={actions.removeChip}
				inputValue={inputValue}
				onInputValueChange={actions.onInputValueChange}
				highlightRef={highlightRef}
				onHighlightedValueChange={handleHighlightedValueChange}
				label={placeholder}
				className={cn(mobileOverlay && "min-h-10")}
			>
				<FilterComboboxInputGroup
					className={cn(className, mobileOverlay && mobileOverlayClassName)}
				>
					<InputGroupAddon className="self-stretch items-start border-r p-0">
						<InputGroupButton
							type="button"
							variant="subtle"
							aria-label="Filters"
							aria-expanded={open}
							aria-haspopup="listbox"
							// Focusing the input opens the same menu, so the button is
							// only a pointer target.
							tabIndex={-1}
							className={cn(
								"h-9.5 min-w-0 shrink-0 rounded-none rounded-l-md pl-2.5 pr-3 text-sm [&>svg]:p-0",
								chipValues.length > 0 && "text-content-primary",
							)}
							onMouseDown={(event) => {
								// Keeps focus in the combobox input, which both menu
								// actions focus, so aria-activedescendant navigation works.
								event.preventDefault();
							}}
							onClick={(event) => {
								// Assistive-technology activation (detail 0) only opens the
								// menu; pointer clicks toggle it.
								if (event.detail === 0) {
									actions.showAllFilters();
									return;
								}
								actions.toggleMenu();
							}}
						>
							<span className="flex size-5 shrink-0 items-center justify-center">
								{chipValues.length > 0 ? (
									<ListFilterActiveIcon
										aria-hidden
										data-testid="filter-active-icon"
										className="size-5!"
									/>
								) : (
									<ListFilterIcon aria-hidden className="size-icon-sm" />
								)}
							</span>
						</InputGroupButton>
					</InputGroupAddon>
					<InputGroupAddon className="h-9.5 self-start px-2">
						<SearchIcon aria-hidden className="size-icon-sm" />
					</InputGroupAddon>
					<FilterComboboxChips>
						{chipValues.map((token) => {
							const {
								category,
								pillToggle,
								labelOnly,
								prefix,
								value,
								displayText,
							} = describeChip(token);
							return (
								<span key={token} className="inline-flex min-w-0 max-w-full">
									<FilterComboboxChip
										value={token}
										removeLabel={`Remove ${displayText}`}
										highlighted={isChipHighlighted(token, false)}
										className={cn(
											labelOnly && labelOnlyChipClassName,
											pillToggle && "rounded-r-none",
										)}
									>
										<ChipLabel prefix={prefix} value={value} />
									</FilterComboboxChip>
									{category && pillToggle && (
										<FilterComboboxChip
											removeLabel={pillToggle.pillRemoveLabel(value)}
											highlighted={isChipHighlighted(token, true)}
											onRemove={(event) => {
												// Assistive-technology activation unmounts the focused
												// pill, so focus moves to the search input.
												if (event.detail === 0) {
													actions.focusInput();
												}
												actions.removeScopePill(category.key);
											}}
											// Only the pill shrinks, so the pair never overflows the field.
											className="min-w-0 rounded-l-none border-l-surface-primary"
										>
											<Tooltip>
												<TooltipTrigger asChild>
													<span className="min-w-0 truncate">
														{pillToggle.pillLabel}
													</span>
												</TooltipTrigger>
												<TooltipContent>
													{scopeState(category.key)?.label ?? ""}
												</TooltipContent>
											</Tooltip>
										</FilterComboboxChip>
									)}
								</span>
							);
						})}
						{activeCategory && typedFreeText.length > 0 && (
							<Badge
								variant="outline"
								size="md"
								data-slot="combobox-chip-search"
								className={cn(chipRowItemHeightClassName, "px-2 font-medium")}
							>
								{typedFreeText}
							</Badge>
						)}
						{/* Decorative draft prefix: the live region already announces
							    "Filtering by <category>", so this stays hidden. */}
						{activeCategory && (
							<Badge
								variant="dashed"
								size="md"
								data-slot="combobox-chip-draft"
								className={cn(chipRowItemHeightClassName, "px-2 font-medium")}
								aria-hidden
							>
								{`${activeCategory.key}:`}
							</Badge>
						)}
						<FilterComboboxChipsInput
							className="focus:placeholder:text-transparent"
							ref={setInputRef}
							aria-label={placeholder}
							aria-invalid={invalid || undefined}
							aria-errormessage={invalid ? errorId : undefined}
							aria-describedby={inputDescription ? descriptionId : undefined}
							placeholder={
								open || chipValues.length > 0 || activeCategory
									? ""
									: placeholder
							}
							onFocus={actions.onInputFocus}
							// A click on the already focused input reopens a dismissed menu.
							onClick={actions.onInputFocus}
							onKeyDown={actions.onInputKeyDown}
						/>
						{chipValues.length >= CLEAR_ALL_MIN_CHIPS && (
							<Badge
								asChild
								variant="outline"
								hover
								className={cn(
									chipRowItemHeightClassName,
									"px-2 font-medium text-content-secondary hover:text-content-primary",
								)}
							>
								<button
									type="button"
									// Cmd+A (Ctrl+A off macOS) then Backspace in the input
									// clears all, so this is a pointer target.
									tabIndex={-1}
									// A click does not move focus to the button, so a focused
									// input keeps it.
									onMouseDown={(event) => event.preventDefault()}
									onClick={(event) => {
										// The button unmounts, as does an open category's search
										// field on wider viewports, so focus either held moves to
										// the input instead of the page body. On mobile, focusing
										// the input would open the keyboard.
										const hadFocus =
											document.activeElement === event.currentTarget;
										// Focus first: focusing the input drops chip
										// announcements, and this one must survive.
										if (hadFocus || (activeCategoryKey !== null && !isMobile)) {
											actions.focusInput();
										}
										actions.clearAll();
									}}
								>
									Clear all
								</button>
							</Badge>
						)}
					</FilterComboboxChips>
				</FilterComboboxInputGroup>
				{/* Outside the popup, so chip changes after Escape are announced. */}
				<FilterComboboxStatus>{liveRegionMessage}</FilterComboboxStatus>
				{inputDescription && (
					<span id={descriptionId} hidden>
						{inputDescription}
					</span>
				)}
				<FilterComboboxContent
					align="start"
					side="bottom"
					avoidCollisions={!isMobile}
					className="relative left-0 w-(--radix-popover-trigger-width) max-w-(--radix-popper-available-width) overflow-visible border-0 bg-transparent shadow-none data-[state=closed]:hidden sm:w-fit"
				>
					{isMobile ? (
						(activeCategoryKey !== null || !mainPanelEmpty) && (
							<div
								data-slot="filter-mobile-panel"
								className={cn(
									menuMaxHeightClassName,
									"flex w-(--radix-popover-trigger-width) max-w-full min-h-0 flex-col overflow-hidden rounded-md border bg-surface-primary p-2 shadow-md",
								)}
							>
								{categoryOptionsList ?? (
									<MainPanel embedded drillIn {...mainPanelProps} />
								)}
							</div>
						)
					) : (
						<FilterComboboxFlyoutRoot onDismiss={actions.dismiss}>
							<div
								// The before/after strips fill the gap to the flyout on
								// either side, so crossing it does not fire onMouseLeave.
								className="relative flex items-start gap-1 overflow-visible before:absolute before:inset-y-0 before:right-full before:w-1 after:absolute after:inset-y-0 after:left-full after:w-1"
								onMouseLeave={() => {
									updateFlyoutCategory(null);
									setHighlightedCategoryKey(undefined);
									actions.setHighlightedValue("");
								}}
							>
								{!mainPanelEmpty && (
									<MainPanel
										// Typed text narrows the category rows, so a click enters
										// the category and drops the text.
										drillIn={
											isCoarsePointer ||
											activeCategoryKey !== null ||
											categoriesNarrowedByText
										}
										{...mainPanelProps}
									/>
								)}
								{categoryOptionsList ??
									(flyoutOptions && (
										<FlyoutCategoryPanel
											key={flyoutOptions.category.key}
											offset={panelOffset}
											flyout={flyoutOptions}
											isOptionSelected={isOptionSelected}
											optionTokenFor={(option) =>
												optionTokenFor(flyoutOptions.category.key, option)
											}
											scope={scopeState(flyoutOptions.category.key)}
											onToggleScope={toggleFlyoutScope}
											onMouseEnter={cancelHoverSwitch}
											onSelectOption={selectFlyoutOption}
										/>
									))}
							</div>
						</FilterComboboxFlyoutRoot>
					)}
				</FilterComboboxContent>
			</FilterComboboxRoot>
			{errorContent}
		</>
	);
}

const OPTION_ITEM_CLASS = "min-h-8.5 gap-2 px-2 py-1.25";
const INLINE_GROUP_CLASS =
	"mt-2 border-t pt-2 first:mt-0 first:border-t-0 first:pt-0";

// Categories with more options than this get a search field in their panel.
export const SEARCHABLE_OPTION_COUNT = 10;

const categoryLoadErrorMessage = (category: FilterCategory | undefined) =>
	optionsLoadErrorMessage(category ? category.label : "filter");

type LoadErrorProps = Readonly<{ message: string; onRetry: () => void }>;

function LoadError({ message, onRetry }: LoadErrorProps) {
	return (
		<div className="flex flex-col items-center gap-2 px-2 py-2.5 text-center text-sm text-content-secondary">
			<span>{message}</span>
			<Button size="sm" variant="outline" onClick={onRetry}>
				Retry
			</Button>
		</div>
	);
}

function EmptyOptions({ message }: { message: string }) {
	return (
		<div className="px-2 py-1.5 text-sm text-content-secondary">{message}</div>
	);
}

function LoadingOptions() {
	return (
		<div className="flex justify-center px-2 py-2.5">
			<Spinner loading size="sm" />
		</div>
	);
}

// Fixed 24px slot so icons, avatars, and status dots of different sizes align.
function OptionIcon({
	children,
}: {
	children: React.ReactNode;
}): React.ReactNode {
	return (
		<span
			aria-hidden
			className="flex size-6 shrink-0 items-center justify-center"
		>
			{children}
		</span>
	);
}

type OptionRowContentProps = Readonly<{
	icon?: React.ReactNode;
	label: React.ReactNode;
	selected: boolean;
}>;

function OptionRowContent({ icon, label, selected }: OptionRowContentProps) {
	return (
		<>
			{icon ? <OptionIcon>{icon}</OptionIcon> : null}
			<span className="min-w-0 truncate">{label}</span>
			{selected && (
				<CheckIcon aria-hidden className="ml-auto size-4 shrink-0" />
			)}
		</>
	);
}

function ChipLabel({
	prefix,
	value,
}: {
	prefix: string;
	value: string;
}): React.ReactNode {
	if (prefix.length === 0) {
		return <span className="min-w-0 truncate">{value}</span>;
	}
	return (
		<>
			<span className="shrink-0 text-content-secondary group-hover/chip:text-content-primary">
				{prefix}:
			</span>
			<span className="min-w-0 truncate text-content-primary">{value}</span>
		</>
	);
}

type InlineSection = {
	category: FilterCategory;
	heading: string;
	rows: readonly {
		token: string;
		selected: boolean;
		showIcon: boolean;
		option: FilterOption;
	}[];
	status: "ready" | "loading" | "failed";
	loadRowValue: string;
};

type ValueSuggestion = {
	categoryLabel: string;
	selected: boolean;
	token: string;
	option: Pick<FilterOption, "label" | "startIcon">;
};

const groupByCategoryLabel = <T extends { categoryLabel: string }>(
	items: readonly T[],
): Array<[string, T[]]> => {
	const groups = new Map<string, T[]>();
	for (const item of items) {
		const group = groups.get(item.categoryLabel);
		if (group) {
			group.push(item);
		} else {
			groups.set(item.categoryLabel, [item]);
		}
	}
	return [...groups];
};

type MainPanelProps = Readonly<{
	listedCategories: readonly FilterCategory[];
	/** Nonzero while the category list is still unknown. */
	categoryPlaceholderCount: number;
	valueSuggestions: readonly ValueSuggestion[];
	inlineSections: readonly InlineSection[];
	typeaheadError: boolean;
	embedded?: boolean;
	/** Clicking a category enters it instead of opening its pointer flyout. */
	drillIn: boolean;
	registerCategoryRow: (
		key: string,
		element: HTMLDivElement | null,
	) => (() => void) | undefined;
	onSelectCategory: (categoryKey: string) => void;
	/**
	 * Opens a category's flyout. Switching from another open flyout waits
	 * `CATEGORY_HOVER_DELAY_MS` unless `immediate`.
	 */
	onOpenFlyout: (categoryKey: string, immediate?: boolean) => void;
	onToggleInlineOption: (token: string) => void;
	onSelectSuggestion: (token: string) => void;
	onRetry: () => void;
	onRetryInlineOptions: (categoryKey: string) => void;
}>;

function MainPanel({
	listedCategories,
	categoryPlaceholderCount,
	valueSuggestions,
	inlineSections,
	typeaheadError,
	embedded = false,
	drillIn,
	registerCategoryRow,
	onSelectCategory,
	onOpenFlyout,
	onToggleInlineOption,
	onSelectSuggestion,
	onRetry,
	onRetryInlineOptions,
}: MainPanelProps) {
	return (
		<FilterComboboxList
			data-slot="filter-main-panel"
			className={cn(
				menuMaxHeightClassName,
				"w-(--radix-popover-trigger-width) max-w-full shrink-0 rounded-md border bg-surface-primary p-2 shadow-md sm:w-64",
				embedded &&
					"w-full rounded-none border-0 bg-transparent p-0 shadow-none",
			)}
			aria-busy={categoryPlaceholderCount > 0 || undefined}
		>
			{Array.from({ length: categoryPlaceholderCount }, (_, index) => (
				<div
					key={`placeholder-${index}`}
					aria-hidden
					data-slot="category-placeholder"
					className={cn(OPTION_ITEM_CLASS, "flex items-center")}
				>
					<Skeleton className="size-4 shrink-0" />
					<Skeleton variant="text" className="w-24" />
				</div>
			))}
			{listedCategories.map((category) => (
				<FilterComboboxItem
					key={category.key}
					ref={(element) => registerCategoryRow(category.key, element)}
					className={OPTION_ITEM_CLASS}
					value={category.key}
					onMouseEnter={() => onOpenFlyout(category.key)}
					onSelect={() => {
						if (drillIn) {
							onSelectCategory(category.key);
							return;
						}
						onOpenFlyout(category.key, true);
					}}
				>
					{category.icon && <OptionIcon>{category.icon}</OptionIcon>}
					<span className="shrink-0">{category.label}</span>
					<ChevronRightIcon aria-hidden className="ml-auto shrink-0" />
				</FilterComboboxItem>
			))}
			{inlineSections.map(
				({ category, heading, rows, status, loadRowValue }) => (
					<FilterComboboxGroup
						className={INLINE_GROUP_CLASS}
						key={category.key}
					>
						<FilterComboboxLabel className="pt-0 opacity-80">
							{heading}
						</FilterComboboxLabel>
						{status === "failed" && (
							<EmptyOptions message={categoryLoadErrorMessage(category)} />
						)}
						{/* One row for loading and Retry keeps cmdk's highlight on it while
					    a Retry runs. */}
						{status !== "ready" && (
							<FilterComboboxItem
								className={cn(
									OPTION_ITEM_CLASS,
									status === "loading" && "justify-center",
								)}
								value={loadRowValue}
								onSelect={() => {
									if (status === "failed") {
										onRetryInlineOptions(category.key);
									}
								}}
							>
								{status === "failed" ? (
									"Retry"
								) : (
									<>
										<Spinner loading size="sm" aria-hidden />
										<span className="sr-only">
											{optionsLoadingMessage(category.label)}
										</span>
									</>
								)}
							</FilterComboboxItem>
						)}
						{rows.map(({ token, option, selected, showIcon }) => (
							<FilterComboboxItem
								className={cn(
									OPTION_ITEM_CLASS,
									selected && "text-content-primary",
								)}
								key={token}
								value={token}
								aria-selected={selected}
								onSelect={() => onToggleInlineOption(token)}
							>
								<OptionRowContent
									icon={showIcon ? option.startIcon : undefined}
									label={option.label}
									selected={selected}
								/>
							</FilterComboboxItem>
						))}
					</FilterComboboxGroup>
				),
			)}
			{groupByCategoryLabel(valueSuggestions).map(
				([categoryLabel, suggestions]) => (
					<FilterComboboxGroup key={categoryLabel}>
						<FilterComboboxLabel>{categoryLabel}</FilterComboboxLabel>
						{suggestions.map((suggestion) => (
							<FilterComboboxItem
								className={cn(
									OPTION_ITEM_CLASS,
									suggestion.selected && "text-content-primary",
								)}
								key={suggestion.token}
								value={suggestion.token}
								aria-selected={suggestion.selected}
								onSelect={() => onSelectSuggestion(suggestion.token)}
							>
								<OptionRowContent
									icon={suggestion.option.startIcon}
									label={suggestion.option.label}
									selected={suggestion.selected}
								/>
							</FilterComboboxItem>
						))}
					</FilterComboboxGroup>
				),
			)}
			{typeaheadError && (
				<LoadError message={SUGGESTIONS_ERROR_MESSAGE} onRetry={onRetry} />
			)}
		</FilterComboboxList>
	);
}

type FlyoutSearchProps = Readonly<{
	label: string;
	value: string;
	onChange: (value: string) => void;
	navigatesList: boolean;
}>;

function FlyoutSearch({
	label,
	value,
	onChange,
	navigatesList,
}: FlyoutSearchProps) {
	return (
		<div className="-mx-2 -mt-2 mb-2 flex items-center border-b px-3">
			<SearchIcon
				aria-hidden
				className="mr-2 size-icon-sm shrink-0 opacity-50"
			/>
			<input
				{...passwordManagerIgnoreProps}
				aria-label={`Search ${label}`}
				// In a keyboard-opened category the main input already searches,
				// so this field is a pointer target whose placeholder is a hint.
				tabIndex={navigatesList ? -1 : undefined}
				className="h-10 w-full bg-transparent py-3 text-sm text-content-primary outline-hidden placeholder:text-content-secondary"
				placeholder={`Search ${label.toLowerCase()}…`}
				value={value}
				onChange={(event) => onChange(event.currentTarget.value)}
				onKeyDown={(event) => {
					const reachesList =
						event.key === "Enter" || isListNavigationKey(event);
					if (navigatesList && reachesList) {
						return;
					}
					event.stopPropagation();
				}}
			/>
		</div>
	);
}

type ScopeState = Readonly<{
	widened: boolean;
	label: string;
	disabled: boolean;
}>;

type FlyoutScopeToggleProps = Readonly<{
	categoryKey: string;
	label: string;
	checked: boolean;
	disabled: boolean;
	onToggle: (categoryKey: string) => void;
}>;

function FlyoutScopeToggle({
	categoryKey,
	label,
	checked,
	disabled,
	onToggle,
}: FlyoutScopeToggleProps) {
	const id = useId();
	return (
		<div className="-mx-2 -mb-2 mt-2 flex items-start gap-2 border-t px-3 py-2.5">
			<Switch
				id={id}
				size="sm"
				className="shrink-0"
				checked={checked}
				disabled={disabled}
				onCheckedChange={() => onToggle(categoryKey)}
				onMouseDown={(event) => event.preventDefault()}
				onKeyDown={(event) => {
					// cmdk would otherwise take Enter to pick the highlighted
					// option instead of toggling the switch.
					event.stopPropagation();
				}}
			/>
			{/* Zero basis so the label wraps to the panel width set by the list. */}
			<label
				htmlFor={id}
				className="w-0 min-w-0 flex-1 text-xs text-content-secondary"
			>
				{label}
			</label>
		</div>
	);
}

type ScopeToggleItemProps = Readonly<{
	categoryKey: string;
	scope: ScopeState;
	onToggle: (categoryKey: string) => void;
}>;

/**
 * The scope switch as the last row of a list navigated from the input, so Up,
 * Down, and Enter reach it like any option.
 */
function ScopeToggleItem({
	categoryKey,
	scope,
	onToggle,
}: ScopeToggleItemProps) {
	return (
		// The divider spans the panel like the flyout's; the row's highlight
		// lines up with the options' highlight.
		<div className="-mx-2 -mb-2 mt-2 shrink-0 border-t py-1 pl-2 pr-3">
			<FilterComboboxItem
				value={SCOPE_TOGGLE_ROW_VALUE}
				disabled={scope.disabled}
				aria-checked={scope.widened}
				onSelect={() => onToggle(categoryKey)}
				className="items-start px-1 text-xs"
			>
				<SwitchIndicator size="sm" checked={scope.widened} />
				{/* Zero basis so the label wraps to the panel width set by the list. */}
				<span className="w-0 min-w-0 flex-1">{scope.label}</span>
			</FilterComboboxItem>
		</div>
	);
}

type OptionsPanelProps = Readonly<{
	category: FilterCategory | undefined;
	/** Rendered inside the mobile panel instead of beside the main menu. */
	embedded?: boolean;
	offset: number;
	/** Shown above the options when the category is searchable. */
	search?: { value: string; onChange: (value: string) => void };
	/**
	 * The options are combobox rows, so list navigation keys and Enter reach
	 * them from the panel's own controls instead of stopping there.
	 */
	navigatesList?: boolean;
	emptyMessage?: string;
	scope: ScopeState | undefined;
	onToggleScope: (categoryKey: string) => void;
	onMouseEnter?: () => void;
	children: React.ReactNode;
}>;

function OptionsPanel({
	category,
	embedded = false,
	offset,
	search,
	navigatesList = false,
	emptyMessage,
	scope,
	onToggleScope,
	onMouseEnter,
	children,
}: OptionsPanelProps) {
	const content = (
		<>
			{search && category && (
				<FlyoutSearch
					label={category.label}
					value={search.value}
					onChange={search.onChange}
					navigatesList={navigatesList}
				/>
			)}
			{children}
			{emptyMessage && <EmptyOptions message={emptyMessage} />}
			{/* A list navigated from the input renders the scope as its own row. */}
			{category && scope && !navigatesList && (
				<FlyoutScopeToggle
					categoryKey={category.key}
					label={scope.label}
					checked={scope.widened}
					disabled={scope.disabled}
					onToggle={onToggleScope}
				/>
			)}
		</>
	);
	if (embedded) {
		return <div className="flex min-h-0 w-full flex-1 flex-col">{content}</div>;
	}
	return (
		<FilterComboboxFlyoutContent
			onMouseEnter={onMouseEnter}
			// A searchable panel is pinned to the top so its search field stays put.
			alignOffset={search ? 0 : offset}
			className={cn(scope && "min-w-60")}
		>
			{content}
		</FilterComboboxFlyoutContent>
	);
}

// The shown flyout's search and state, or undefined when no flyout is
// shown. FilterCombobox owns it so the live region announces what the panel
// shows.
const useFlyoutOptions = (
	category: FilterCategory | undefined,
	optionsByKey: ReadonlyMap<string, readonly FilterOption[]>,
	erroredKeys: ReadonlySet<string>,
	retryOptions: (categoryKey: string) => void,
) => {
	const categoryKey = category?.key;
	// Showing another flyout, or none, clears the search.
	const [search, setSearch] = useState({ categoryKey, query: "" });
	if (search.categoryKey !== categoryKey) {
		setSearch({ categoryKey, query: "" });
	}
	const query = search.categoryKey === categoryKey ? search.query : "";
	const setQuery = (next: string) => setSearch({ categoryKey, query: next });
	const trimmedQuery = query.trim();
	// A typed search calls `getOptions` with the trimmed text after the
	// debounce. The debounced text is tagged with its flyout, so it never
	// reaches another flyout's loader.
	const searchKey =
		categoryKey !== undefined && trimmedQuery.length > 0
			? `${categoryKey}\n${trimmedQuery}`
			: "";
	const debouncedSearchKey = useDebouncedValue(searchKey, SEARCH_DEBOUNCE_MS);
	const debouncedQuery = debouncedSearchKey === searchKey ? trimmedQuery : "";
	const searchResults = useQuery(
		filterComboboxOptions(
			category?.optionsKey ?? "",
			category?.getOptions,
			debouncedQuery,
			category !== undefined && debouncedQuery.length > 0,
		),
	);
	if (!category) {
		return undefined;
	}
	const options = optionsByKey.get(category.key);
	const optionsError = erroredKeys.has(category.key);
	const searched = trimmedQuery.length > 0;
	const searchSettled = debouncedQuery === trimmedQuery;
	const failed =
		optionsError || (searched && searchSettled && searchResults.isError);
	const { options: shownRows, loading } = shownOptions({
		unfiltered: options,
		results: searchSettled ? searchResults.data : undefined,
		text: trimmedQuery,
		failed,
	});
	const filteredOptions = shownRows ?? [];
	const empty = !loading && !failed && filteredOptions.length === 0;
	return {
		category,
		query,
		setQuery,
		filteredOptions,
		searchable: (options?.length ?? 0) > SEARCHABLE_OPTION_COUNT,
		loading,
		failed,
		retry: optionsError
			? () => retryOptions(category.key)
			: () => void searchResults.refetch(),
		emptyMessage: empty ? optionsEmptyText(searched) : undefined,
		statusMessage: optionsStatusMessage({
			label: category.label,
			loading,
			failed,
			empty,
			searched,
		}),
	};
};

type FlyoutCategoryPanelProps = Readonly<{
	offset: number;
	flyout: NonNullable<ReturnType<typeof useFlyoutOptions>>;
	isOptionSelected: (option: FilterOption, token: string) => boolean;
	optionTokenFor: (option: FilterOption) => string;
	scope: ScopeState | undefined;
	onToggleScope: (categoryKey: string) => void;
	onMouseEnter: () => void;
	onSelectOption: (token: string) => void;
}>;

function FlyoutCategoryPanel({
	offset,
	flyout,
	isOptionSelected,
	optionTokenFor,
	scope,
	onToggleScope,
	onMouseEnter,
	onSelectOption,
}: FlyoutCategoryPanelProps) {
	const {
		category,
		query,
		setQuery,
		filteredOptions,
		searchable,
		loading,
		failed,
		retry,
		emptyMessage,
	} = flyout;

	return (
		<OptionsPanel
			category={category}
			offset={offset}
			search={searchable ? { value: query, onChange: setQuery } : undefined}
			emptyMessage={emptyMessage}
			scope={scope}
			onToggleScope={onToggleScope}
			onMouseEnter={onMouseEnter}
		>
			{loading && <LoadingOptions />}
			{failed && (
				<LoadError
					message={categoryLoadErrorMessage(category)}
					onRetry={retry}
				/>
			)}
			<div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pr-1">
				{filteredOptions.map((option) => {
					const token = optionTokenFor(option);
					const selected = isOptionSelected(option, token);
					return (
						<button
							className={cn(
								"flex min-h-8.5 w-full items-center gap-2 rounded-sm px-2 py-1.25 text-left text-sm font-normal text-nowrap text-content-secondary hover:bg-surface-secondary hover:text-content-primary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-content-link",
								selected && "text-content-primary",
							)}
							key={token}
							type="button"
							aria-pressed={selected}
							// Keep focus in the combobox input so keyboard navigation continues.
							onMouseDown={(event) => event.preventDefault()}
							onClick={() => onSelectOption(token)}
						>
							<OptionRowContent
								icon={option.startIcon}
								label={option.label}
								selected={selected}
							/>
						</button>
					);
				})}
			</div>
		</OptionsPanel>
	);
}

type CategoryOptionsListProps = Readonly<{
	/** Mobile drill-in: fills the panel and uses the main input as search. */
	embedded: boolean;
	offset: number;
	category: FilterCategory | undefined;
	options: readonly FilterOption[] | undefined;
	optionsLoading: boolean;
	optionsError: boolean;
	emptyMessage: string | undefined;
	/** Size of the category's unfiltered option list, when cached. */
	unfilteredOptionCount: number | undefined;
	isOptionSelected: (option: FilterOption, token: string) => boolean;
	optionTokenFor: (option: FilterOption) => string;
	scope: ScopeState | undefined;
	onToggleScope: (categoryKey: string) => void;
	searchValue: string;
	onSearchChange: (value: string) => void;
	onRetry: () => void;
	onSelectOption: (token: string) => void;
}>;

function CategoryOptionsList({
	embedded,
	offset,
	category,
	options,
	optionsLoading,
	optionsError,
	emptyMessage,
	unfilteredOptionCount,
	isOptionSelected,
	optionTokenFor,
	scope,
	onToggleScope,
	searchValue,
	onSearchChange,
	onRetry,
	onSelectOption,
}: CategoryOptionsListProps) {
	if (optionsError) {
		return (
			<OptionsPanel
				category={category}
				embedded={embedded}
				offset={offset}
				scope={scope}
				onToggleScope={onToggleScope}
			>
				<LoadError
					message={categoryLoadErrorMessage(category)}
					onRetry={onRetry}
				/>
			</OptionsPanel>
		);
	}

	// Decided from the unfiltered list so the search field stays mounted while
	// results load or shrink.
	const searchable =
		!embedded &&
		(unfilteredOptionCount ?? options?.length ?? 0) > SEARCHABLE_OPTION_COUNT;

	return (
		<OptionsPanel
			category={category}
			embedded={embedded}
			offset={offset}
			search={
				searchable
					? { value: searchValue, onChange: onSearchChange }
					: undefined
			}
			navigatesList
			scope={scope}
			onToggleScope={onToggleScope}
		>
			{optionsLoading && <LoadingOptions />}
			{/* Above the list, which may only hold options and groups. */}
			{emptyMessage && <EmptyOptions message={emptyMessage} />}
			{/* The options scroll in their own area, so the scope row stays below
			    them inside the list cmdk navigates. */}
			<FilterComboboxList
				className={cn(
					"flex min-h-0 flex-1 flex-col overflow-visible p-0",
					"*:flex *:min-h-0 *:flex-1 *:flex-col",
				)}
			>
				<div
					// The scroller leaves the Tab order; the input moves the highlight.
					role="group"
					tabIndex={-1}
					className="min-h-0 flex-1 touch-pan-y scroll-py-1 overflow-y-auto overscroll-contain pr-1 outline-hidden"
				>
					{options?.map((option) => {
						const token = optionTokenFor(option);
						const selected = isOptionSelected(option, token);
						return (
							<FilterComboboxItem
								className={cn(
									OPTION_ITEM_CLASS,
									selected && "text-content-primary",
								)}
								key={token}
								value={token}
								aria-selected={selected}
								onSelect={() => onSelectOption(token)}
							>
								<OptionRowContent
									icon={option.startIcon}
									label={option.label}
									selected={selected}
								/>
							</FilterComboboxItem>
						);
					})}
				</div>
				{category && scope && (
					<ScopeToggleItem
						categoryKey={category.key}
						scope={scope}
						onToggle={onToggleScope}
					/>
				)}
			</FilterComboboxList>
		</OptionsPanel>
	);
}
