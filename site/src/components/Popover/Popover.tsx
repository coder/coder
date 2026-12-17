/**
 * Copied from shadcn/ui and modified on 12/13/2024
 * @see {@link https://ui.shadcn.com/docs/components/popover}
 */

import { cn } from "cn";
import { Popover as PopoverPrimitive } from "radix-ui";

export type PopoverContentProps = React.ComponentProps<
	typeof PopoverPrimitive.Content
> & {
	disablePortal?: boolean;
};

export const Popover = PopoverPrimitive.Root;

export const PopoverTrigger = PopoverPrimitive.Trigger;

export const PopoverAnchor = PopoverPrimitive.Anchor;

/** Closes the current popover unless the click's default action is prevented. */
export const PopoverClose = PopoverPrimitive.Close;

export const PopoverContent: React.FC<PopoverContentProps> = ({
	className,
	align = "center",
	sideOffset = 4,
	disablePortal,
	onWheel,
	onTouchMove,
	...props
}) => {
	const content = (
		<PopoverPrimitive.Content
			align={align}
			sideOffset={sideOffset}
			collisionPadding={16}
			// An open Dialog's scroll lock cancels wheel and touch scrolling
			// outside the dialog content, including this portaled popover. Keep
			// those events from reaching the lock's document listener.
			onWheel={(event) => {
				onWheel?.(event);
				event.stopPropagation();
			}}
			onTouchMove={(event) => {
				onTouchMove?.(event);
				event.stopPropagation();
			}}
			className={cn(
				"z-50 w-72 rounded-md border bg-surface-primary",
				"text-content-primary shadow-md outline-hidden ease-out-strong",
				"max-h-(--radix-popper-available-height) max-w-(--radix-popper-available-width) overflow-y-auto",
				"origin-(--radix-popper-transform-origin)",
				"data-[state=open]:animate-in data-[state=closed]:animate-out",
				"data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0",
				"data-[state=closed]:zoom-out-95 data-[state=open]:zoom-in-95",
				"data-[state=open]:data-[side=bottom]:slide-in-from-top-2 data-[state=open]:data-[side=left]:slide-in-from-right-2",
				"data-[state=open]:data-[side=right]:slide-in-from-left-2 data-[state=open]:data-[side=top]:slide-in-from-bottom-2",
				className,
			)}
			{...props}
		/>
	);

	return disablePortal ? (
		content
	) : (
		<PopoverPrimitive.Portal>{content}</PopoverPrimitive.Portal>
	);
};
