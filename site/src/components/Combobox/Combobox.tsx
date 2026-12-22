import { useCommandState } from "cmdk";
import { cn } from "cn";
import { CheckIcon } from "lucide-react";
import { Slot } from "radix-ui";
import type React from "react";
import {
	createContext,
	useContext,
	useEffect,
	useId,
	useRef,
	useState,
} from "react";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Button } from "#/components/Button/Button";
import {
	Command,
	CommandEmpty,
	CommandInput,
	CommandItem,
	CommandList,
} from "#/components/Command/Command";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";

type ComboboxContextProps = {
	open: boolean;
	setOpen: (open: boolean) => void;
	value: string | undefined;
	onValueChange: ((value: string | undefined) => void) | undefined;
	selectedItemRef: React.RefObject<HTMLDivElement | null>;
	trigger: HTMLButtonElement | null;
	setTrigger: (trigger: HTMLButtonElement | null) => void;
};

const ComboboxContext = createContext<ComboboxContextProps | null>(null);

function useCombobox() {
	const context = useContext(ComboboxContext);
	if (!context) {
		throw new Error("useCombobox must be used within a <Combobox />");
	}
	return context;
}

type ComboboxProps = {
	value?: string;
	onValueChange?: (value: string | undefined) => void;
} & React.ComponentProps<typeof Popover>;

export const Combobox = ({
	children,
	open: controlledOpen,
	onOpenChange: controlledOnOpenChange,
	value,
	onValueChange,
	...props
}: ComboboxProps) => {
	const [internalOpen, setInternalOpen] = useState(false);
	const selectedItemRef = useRef<HTMLDivElement>(null);
	const [trigger, setTrigger] = useState<HTMLButtonElement | null>(null);

	// Use controlled state if provided, otherwise use internal state
	const open = controlledOpen ?? internalOpen;
	const setOpen = controlledOnOpenChange ?? setInternalOpen;

	return (
		<ComboboxContext.Provider
			value={{
				open,
				setOpen,
				value,
				onValueChange,
				selectedItemRef,
				trigger,
				setTrigger,
			}}
		>
			<Popover open={open} onOpenChange={setOpen} {...props}>
				{children}
			</Popover>
		</ComboboxContext.Provider>
	);
};

/**
 * Opens the combobox. Its rendered id names the dropdown dialog, so an
 * `asChild` trigger may keep its own id for a `<label htmlFor>`.
 */
export const ComboboxTrigger: React.FC<
	Omit<React.ComponentProps<typeof PopoverTrigger>, "ref">
> = (props) => {
	const { setTrigger } = useCombobox();
	const fallbackId = useId();

	return <PopoverTrigger id={fallbackId} ref={setTrigger} {...props} />;
};

/** An option shown in a `ComboboxButton` trigger. */
export type ComboboxOption = {
	startIcon?: React.ReactNode;
	label: string;
	value: string;
};

type ComboboxButtonProps = Omit<React.ComponentProps<"button">, "children"> & {
	width?: number;
	selectedOption?: ComboboxOption;
	placeholder?: string;
};

export const ComboboxButton = ({
	className,
	width,
	selectedOption,
	placeholder,
	ref,
	...props
}: ComboboxButtonProps) => {
	const { open: isPopoverOpen } = useCombobox();
	const labelRef = useRef<HTMLSpanElement>(null);
	const [isTooltipOpen, setIsTooltipOpen] = useState(false);
	const label = selectedOption?.label ?? placeholder;

	return (
		<Tooltip
			open={isTooltipOpen}
			// Measured on open rather than on render, so a text spacing override
			// applied after mount still reveals the full label. Stays closed while
			// the popover is open so it never covers the list.
			onOpenChange={(open) => {
				const span = labelRef.current;
				setIsTooltipOpen(
					open &&
						!isPopoverOpen &&
						span !== null &&
						span.scrollWidth > span.clientWidth,
				);
			}}
		>
			<TooltipTrigger asChild>
				<Button
					className={cn(
						"flex items-center justify-between shrink-0 grow gap-2 pr-1.5",
						className,
					)}
					style={{ flexBasis: width }}
					variant="outline"
					ref={ref}
					{...props}
				>
					{selectedOption?.startIcon}
					<span
						ref={labelRef}
						className="text-left block overflow-hidden text-ellipsis grow"
					>
						{label}
					</span>
					<ChevronDownIcon className="size-icon-sm" />
				</Button>
			</TooltipTrigger>
			<TooltipContent side="bottom" align="start" className="max-w-65">
				{label}
			</TooltipContent>
		</Tooltip>
	);
};

const ComboboxFocusContext = createContext<{
	inputRef?: React.RefObject<HTMLInputElement | null>;
	listRef?: React.RefObject<HTMLDivElement | null>;
}>({});

type ComboboxContentProps = React.ComponentProps<typeof PopoverContent> & {
	shouldFilter?: boolean;
	/** Accessible name for the search input. */
	label?: string;
};

export const ComboboxContent = ({
	children,
	className,
	ref,
	shouldFilter,
	label,
	onOpenAutoFocus,
	...props
}: ComboboxContentProps) => {
	const { value, selectedItemRef, trigger } = useCombobox();
	const inputRef = useRef<HTMLInputElement>(null);
	const listRef = useRef<HTMLDivElement>(null);

	return (
		<PopoverContent
			ref={ref}
			aria-labelledby={trigger?.id}
			className={cn(
				"flex w-auto flex-col overflow-y-hidden text-sm",
				className,
			)}
			onOpenAutoFocus={(event) => {
				onOpenAutoFocus?.(event);
				// The list cannot scroll until the popover is placed and its height
				// is limited, which happens before the next frame.
				requestAnimationFrame(() => {
					selectedItemRef.current?.scrollIntoView({ block: "nearest" });
				});
				// Without a search input, focus would land on the popover itself,
				// where the arrow keys never reach the command list.
				if (!event.defaultPrevented && !inputRef.current) {
					event.preventDefault();
					listRef.current?.focus();
				}
			}}
			{...props}
		>
			<Command
				defaultValue={value}
				shouldFilter={shouldFilter}
				label={label}
				className="min-h-0 flex-1"
			>
				<ComboboxFocusContext.Provider value={{ inputRef, listRef }}>
					{children}
				</ComboboxFocusContext.Provider>
			</Command>
		</PopoverContent>
	);
};

export const ComboboxInput: React.FC<
	React.ComponentProps<typeof CommandInput>
> = (props) => {
	const { inputRef } = useContext(ComboboxFocusContext);
	return (
		<Slot.Root ref={inputRef}>
			<CommandInput {...props} />
		</Slot.Root>
	);
};

export const ComboboxList: React.FC<
	React.ComponentProps<typeof CommandList>
> = ({ className, ...props }) => {
	const { listRef } = useContext(ComboboxFocusContext);
	const search = useCommandState((state) => state.search);
	const previousSearchRef = useRef(search);

	// A new search highlights the first match, but cmdk scrolls to the previous
	// highlight. Skip the first render to keep the chosen option in view on open.
	useEffect(() => {
		if (search !== previousSearchRef.current && listRef?.current) {
			listRef.current.scrollTop = 0;
		}
		previousSearchRef.current = search;
	}, [search, listRef]);

	return (
		<Slot.Root ref={listRef}>
			<CommandList
				className={cn(
					"max-h-none min-h-0 flex-1 p-2 outline-hidden",
					className,
				)}
				{...props}
			/>
		</Slot.Root>
	);
};

export const ComboboxItem = ({
	children,
	className,
	onSelect,
	value,
	...props
}: React.ComponentProps<typeof CommandItem>) => {
	const {
		setOpen,
		value: selectedValue,
		onValueChange,
		selectedItemRef,
	} = useCombobox();
	const isSelected = value === selectedValue;

	return (
		<CommandItem
			ref={isSelected ? selectedItemRef : undefined}
			value={value}
			aria-selected={isSelected}
			className={className}
			onSelect={(itemValue) => {
				setOpen(false);
				// Toggle behavior: selecting the same value deselects it.
				const newValue = itemValue === selectedValue ? undefined : itemValue;
				onValueChange?.(newValue);
				onSelect?.(itemValue);
			}}
			{...props}
		>
			{children}
			<CheckIcon
				className={cn(
					"ml-2 size-4 min-w-0 shrink-0",
					isSelected ? "opacity-100" : "opacity-0",
				)}
			/>
		</CommandItem>
	);
};

export const ComboboxEmpty = CommandEmpty;
