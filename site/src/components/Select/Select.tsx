/**
 * Copied from shadc/ui on 13/01/2025
 * @see {@link https://ui.shadcn.com/docs/components/select}
 */

import { cn } from "cn";
import {
	CheckIcon,
	ChevronUpIcon,
	ChevronDownIcon as LucideChevronDown,
} from "lucide-react";
import { Select as SelectPrimitive } from "radix-ui";
import { useId } from "react";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";

export const Select = SelectPrimitive.Root;

export const SelectGroup = SelectPrimitive.Group;

export const SelectValue = SelectPrimitive.Value;

type SelectTriggerProps = React.ComponentProps<typeof SelectPrimitive.Trigger>;

export const SelectTrigger: React.FC<SelectTriggerProps> = ({
	className,
	children,
	...props
}) => (
	<SelectPrimitive.Trigger
		className={cn(
			"flex h-10 w-full font-medium items-center justify-between whitespace-nowrap rounded-md",
			"border bg-transparent px-3 py-2 text-sm shadow-xs",
			"ring-offset-surface-primary text-content-secondary placeholder:text-content-secondary",
			"disabled:cursor-not-allowed disabled:opacity-50 [&>span]:line-clamp-1",
			"focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link group",
			className,
		)}
		{...props}
	>
		{children}
		<SelectPrimitive.Icon asChild>
			<ChevronDownIcon className="size-icon-sm cursor-pointer text-content-secondary transition-colors hover:text-content-primary group-hover:text-content-primary" />
		</SelectPrimitive.Icon>
	</SelectPrimitive.Trigger>
);

type LabeledSelectTriggerProps = Omit<SelectTriggerProps, "children"> & {
	/** Visible label, such as "Status". */
	label: string;
	/** Value text shown when nothing is selected, such as "All". */
	placeholder?: string;
	/** Shows the value after the label. When false, only the label shows. */
	showValue: boolean;
};

/**
 * A trigger for toolbar filters that shows its label inside the button: just
 * the label while unfiltered, and `Label: value` once a value is picked. The
 * accessible name is always `Label: value`, so screen readers hear the value
 * in both states.
 */
export const LabeledSelectTrigger: React.FC<LabeledSelectTriggerProps> = ({
	label,
	placeholder,
	showValue,
	className,
	...props
}) => {
	const id = useId();

	// Visually hiding only the colon would name this "Label : value", because
	// sr-only is absolutely positioned, which makes it block-level. So the
	// unfiltered state hides "Label:" whole and shows an aria-hidden copy.
	return (
		<SelectTrigger
			// Radix's combobox trigger takes no name from its content.
			aria-labelledby={`${id}-label ${id}-value`}
			className={cn("justify-start gap-1", className)}
			{...props}
		>
			<span id={`${id}-label`} className={showValue ? "shrink-0" : "sr-only"}>
				{label}:
			</span>
			{!showValue && (
				<span aria-hidden="true" className="mr-auto">
					{label}
				</span>
			)}
			<span
				id={`${id}-value`}
				// `*:flex` is needed here because without it, the text to the right of the
				// status indicator dot would be pushed up / vertically misaligned with the
				// slabel, since the bottom of the dot would be used as the text baseline
				className={showValue ? "mr-auto *:flex" : "sr-only"}
			>
				<SelectPrimitive.Value placeholder={placeholder} />
			</span>
		</SelectTrigger>
	);
};

const SelectScrollUpButton: React.FC<
	React.ComponentProps<typeof SelectPrimitive.ScrollUpButton>
> = ({ className, ...props }) => (
	<SelectPrimitive.ScrollUpButton
		className={cn(
			"flex cursor-default items-center justify-center py-1",
			className,
		)}
		{...props}
	>
		<ChevronUpIcon className="size-icon-sm" />
	</SelectPrimitive.ScrollUpButton>
);

const SelectScrollDownButton: React.FC<
	React.ComponentProps<typeof SelectPrimitive.ScrollDownButton>
> = ({ className, ...props }) => {
	return (
		<SelectPrimitive.ScrollDownButton
			className={cn(
				"flex cursor-default items-center justify-center py-1",
				className,
			)}
			{...props}
		>
			<LucideChevronDown className="size-icon-sm cursor-pointer text-content-secondary hover:text-content-primary" />
		</SelectPrimitive.ScrollDownButton>
	);
};

export const SelectContent: React.FC<
	React.ComponentProps<typeof SelectPrimitive.Content>
> = ({ className, children, position = "popper", ...props }) => (
	<SelectPrimitive.Portal>
		<SelectPrimitive.Content
			className={cn(
				"relative z-50 max-h-[min(24rem,var(--radix-select-content-available-height,24rem))] min-w-32 overflow-hidden rounded-md border ",
				"max-w-(--radix-select-content-available-width) ",
				"bg-surface-primary text-content-primary shadow-md",
				"origin-(--radix-popper-transform-origin) ease-out-strong ",
				"data-[state=open]:animate-in data-[state=closed]:animate-out data-[state=closed]:fade-out-0 ",
				"data-[state=open]:fade-in-0 data-[state=closed]:zoom-out-95 data-[state=open]:zoom-in-95 ",
				"data-[state=open]:data-[side=bottom]:slide-in-from-top-2 data-[state=open]:data-[side=left]:slide-in-from-right-2 ",
				"data-[state=open]:data-[side=right]:slide-in-from-left-2 data-[state=open]:data-[side=top]:slide-in-from-bottom-2",
				// Keep the popper offset in transform so enter animations replace it like Tailwind v3.
				position === "popper" &&
					"data-[side=bottom]:transform-[translateY(var(--spacing))] data-[side=left]:transform-[translateX(--spacing(-1))] data-[side=right]:transform-[translateX(var(--spacing))] data-[side=top]:transform-[translateY(--spacing(-1))]",
				className,
			)}
			position={position}
			{...props}
		>
			<SelectScrollUpButton />
			<SelectPrimitive.Viewport
				className={cn(
					"p-1",
					position === "popper" &&
						"h-(--radix-select-trigger-height) w-full min-w-(--radix-select-trigger-width)",
				)}
			>
				{children}
			</SelectPrimitive.Viewport>
			<SelectScrollDownButton />
		</SelectPrimitive.Content>
	</SelectPrimitive.Portal>
);

export const SelectLabel: React.FC<
	React.ComponentProps<typeof SelectPrimitive.Label>
> = ({ className, ...props }) => {
	return (
		<SelectPrimitive.Label
			className={cn("px-2 py-1.5 text-sm font-semibold", className)}
			{...props}
		/>
	);
};

type SelectItemProps = React.ComponentProps<typeof SelectPrimitive.Item> & {
	/** Secondary text shown in the menu, but not in the selected value. */
	description?: string;
};

/** A select option with optional secondary text. */
export const SelectItem: React.FC<SelectItemProps> = ({
	className,
	children,
	description,
	"aria-describedby": describedBy,
	...props
}) => {
	const descriptionId = useId();

	return (
		<SelectPrimitive.Item
			className={cn(
				"relative flex w-full cursor-default select-none items-center rounded-sm py-1.5 ",
				"pl-2 pr-8 text-sm text-content-secondary outline-hidden focus:bg-surface-secondary ",
				"focus:text-content-primary data-disabled:pointer-events-none data-disabled:opacity-50",
				"focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-content-link",
				description &&
					"flex-col items-start gap-0.5 wrap-anywhere text-content-primary",
				className,
			)}
			aria-describedby={
				cn(describedBy, description && descriptionId) || undefined
			}
			{...props}
		>
			<span className="absolute right-2 top-1/2 -translate-y-1/2 flex items-center justify-center">
				<SelectPrimitive.ItemIndicator className="size-icon-sm">
					<CheckIcon className="size-icon-sm" />
				</SelectPrimitive.ItemIndicator>
			</span>
			<SelectPrimitive.ItemText>{children}</SelectPrimitive.ItemText>
			{description && (
				<span id={descriptionId} className="text-xs text-content-secondary">
					{description}
				</span>
			)}
		</SelectPrimitive.Item>
	);
};
