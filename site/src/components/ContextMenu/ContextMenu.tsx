/**
 * Adapted from `DropdownMenu.tsx` to wrap Radix's ContextMenu primitive.
 * Shares menu styling with DropdownMenu via `menuClasses.ts` so the
 * click-triggered and right-click-triggered menus stay in visual sync
 * by construction.
 * @see {@link https://www.radix-ui.com/primitives/docs/components/context-menu}
 */

import { cn } from "cn";
import { ChevronRightIcon } from "lucide-react";
import { ContextMenu as ContextMenuPrimitive } from "radix-ui";
import {
	menuContentClass,
	menuItemClass,
	menuSeparatorClass,
	menuSubContentOffsets,
	withMenuInputTracking,
} from "../DropdownMenu/menuClasses";

export const ContextMenu = ContextMenuPrimitive.Root;

export const ContextMenuTrigger = ContextMenuPrimitive.Trigger;

const stopRightClick = (event: React.MouseEvent) => {
	if (event.button === 2) {
		event.preventDefault();
		event.stopPropagation();
	}
};

/**
 * Spread on a menu button inside a row that has its own context menu, so a
 * right-click on the button does not also open the row's context menu.
 */
export const preventRowContextMenuProps = {
	onContextMenuCapture: (event: React.MouseEvent) => {
		event.preventDefault();
		event.stopPropagation();
	},
	onMouseDownCapture: stopRightClick,
	onPointerDownCapture: stopRightClick,
};

/** @public */
export const ContextMenuGroup = ContextMenuPrimitive.Group;

/** @public */
export const ContextMenuRadioGroup = ContextMenuPrimitive.RadioGroup;

export const ContextMenuContent: React.FC<
	React.ComponentProps<typeof ContextMenuPrimitive.Content>
> = ({ className, onPointerDown, onPointerMove, onKeyDown, ...props }) => {
	return (
		<ContextMenuPrimitive.Portal>
			<ContextMenuPrimitive.Content
				className={cn(menuContentClass, className)}
				{...withMenuInputTracking({ onPointerDown, onPointerMove, onKeyDown })}
				{...props}
			/>
		</ContextMenuPrimitive.Portal>
	);
};

type ContextMenuItemProps = React.ComponentProps<
	typeof ContextMenuPrimitive.Item
> & {
	inset?: boolean;
};

export const ContextMenuItem: React.FC<ContextMenuItemProps> = ({
	className,
	inset,
	...props
}) => {
	return (
		<ContextMenuPrimitive.Item
			className={cn(menuItemClass, inset && "pl-8", className)}
			{...props}
		/>
	);
};

export const ContextMenuSub = ContextMenuPrimitive.Sub;

export const ContextMenuSubTrigger: React.FC<
	React.ComponentProps<typeof ContextMenuPrimitive.SubTrigger> & {
		inset?: boolean;
	}
> = ({ className, inset, children, ...props }) => {
	return (
		<ContextMenuPrimitive.SubTrigger
			className={cn(menuItemClass, inset && "pl-8", className)}
			{...props}
		>
			{children}
			<ChevronRightIcon className="ml-auto size-3.5" />
		</ContextMenuPrimitive.SubTrigger>
	);
};

export const ContextMenuSubContent: React.FC<
	React.ComponentProps<typeof ContextMenuPrimitive.SubContent>
> = ({ className, onPointerDown, onPointerMove, onKeyDown, ...props }) => {
	return (
		<ContextMenuPrimitive.Portal>
			<ContextMenuPrimitive.SubContent
				className={cn(menuContentClass, className)}
				{...menuSubContentOffsets}
				{...withMenuInputTracking({ onPointerDown, onPointerMove, onKeyDown })}
				{...props}
			/>
		</ContextMenuPrimitive.Portal>
	);
};

export const ContextMenuSeparator: React.FC<
	React.ComponentProps<typeof ContextMenuPrimitive.Separator>
> = ({ className, ...props }) => {
	return (
		<ContextMenuPrimitive.Separator
			className={cn([menuSeparatorClass], className)}
			{...props}
		/>
	);
};
