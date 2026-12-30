/**
 * Copied from shadc/ui on 11/13/2024
 * @see {@link https://ui.shadcn.com/docs/components/dialog}
 */
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "cn";
import { Dialog as DialogPrimitive } from "radix-ui";
import { useRef } from "react";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import { ignoreToastPointerDown } from "#/components/Toaster/Toaster";

export const Dialog = DialogPrimitive.Root;

export const DialogTrigger = DialogPrimitive.Trigger;

const DialogPortal = DialogPrimitive.Portal;

export const DialogClose = DialogPrimitive.Close;

const DialogOverlay: React.FC<
	React.ComponentProps<typeof DialogPrimitive.Overlay> & { animate: boolean }
> = ({ animate, className, ...props }) => {
	return (
		<DialogPrimitive.Overlay
			className={cn(
				"fixed inset-0 z-50 bg-overlay ease-out-strong",
				animate &&
					"data-[state=open]:animate-in data-[state=closed]:animate-out",
				animate && "data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0",
				className,
			)}
			{...props}
		/>
	);
};

const dialogVariants = cva(
	cn(
		"fixed left-[50%] top-[50%] z-50 grid max-h-[90vh] w-full max-w-lg gap-6 overflow-y-auto",
		"border bg-surface-primary p-8 shadow-lg duration-200 ease-out-strong sm:rounded-lg",
		"-translate-1/2 outline-hidden",
		"data-[state=open]:animate-in data-[state=closed]:animate-out",
		"data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0",
		"data-[state=closed]:zoom-out-95 data-[state=open]:zoom-in-95",
	),
	{
		variants: {
			variant: {
				destructive: "border-border-destructive",
			},
		},
	},
);

type DialogContentProps = React.ComponentProps<typeof DialogPrimitive.Content> &
	VariantProps<typeof dialogVariants> & { animateOverlay?: boolean };

export const DialogContent: React.FC<DialogContentProps> = ({
	className,
	variant,
	animateOverlay = true,
	onPointerDownOutside,
	onOpenAutoFocus,
	onCloseAutoFocus,
	children,
	...props
}) => {
	const openerRef = useRef<HTMLElement | null>(null);

	return (
		<DialogPortal>
			<DialogOverlay animate={animateOverlay} />
			<DialogPrimitive.Content
				className={cn(dialogVariants({ variant }), className)}
				onPointerDownOutside={ignoreToastPointerDown(onPointerDownOutside)}
				onOpenAutoFocus={(event) => {
					if (document.activeElement instanceof HTMLElement) {
						openerRef.current = document.activeElement;
					}
					onOpenAutoFocus?.(event);
				}}
				onCloseAutoFocus={(event) => {
					onCloseAutoFocus?.(event);
					const opener = openerRef.current;
					openerRef.current = null;
					if (event.defaultPrevented || !opener) {
						return;
					}
					// Radix returns focus only to a DialogTrigger, so a dialog opened
					// from state drops focus to the body. Radix's handler runs after this
					// one; step in only if it left focus on the body.
					queueMicrotask(() => {
						if (
							document.activeElement === document.body &&
							opener.isConnected
						) {
							opener.focus();
						}
					});
				}}
				{...props}
			>
				{children}
			</DialogPrimitive.Content>
		</DialogPortal>
	);
};

export const DialogHeader: React.FC<React.ComponentProps<"div">> = ({
	className,
	...props
}) => {
	return (
		<div
			className={cn(
				"flex flex-col space-y-5 text-center sm:text-left",
				className,
			)}
			{...props}
		/>
	);
};

export const DialogFooter: React.FC<React.ComponentProps<"div">> = ({
	className,
	...props
}) => {
	return (
		<div
			className={cn(
				"flex flex-col-reverse sm:flex-row sm:justify-end sm:space-x-2",
				className,
			)}
			{...props}
		/>
	);
};

type DialogActionsProps = {
	/** Text to display in the confirm button */
	confirmText?: React.ReactNode;
	/** Whether or not confirm is loading, also disables cancel when true */
	confirmLoading?: boolean;
	/** Whether or not the submit button is disabled */
	confirmDisabled?: boolean;
	/** Whether the confirm button triggers a destructive action or not */
	confirmVariant?: React.ComponentProps<typeof Button>["variant"];
	/** Called when confirm is clicked */
	onConfirm?: () => void;

	/** Text to display in the cancel button */
	cancelText?: string;
	/** Called when cancel is clicked */
	onCancel?: () => void;
};

/**
 * Quickly handles most modals actions, some combination of a cancel and confirm button
 */
export const DialogActions: React.FC<DialogActionsProps> = ({
	confirmText = "Confirm",
	confirmLoading = false,
	confirmDisabled = false,
	confirmVariant,
	onConfirm,

	cancelText = "Cancel",
	onCancel,
}) => {
	return (
		<>
			{onCancel && (
				<Button
					disabled={confirmLoading}
					onClick={(e) => {
						e.stopPropagation();
						onCancel();
					}}
					variant="outline"
				>
					{cancelText}
				</Button>
			)}

			{onConfirm && (
				<Button
					variant={confirmVariant}
					disabled={confirmLoading || confirmDisabled}
					onClick={onConfirm}
					data-testid="confirm-button"
					type="submit"
				>
					<Spinner loading={confirmLoading} />
					{confirmText}
				</Button>
			)}
		</>
	);
};

export const DialogTitle: React.FC<
	React.ComponentProps<typeof DialogPrimitive.Title>
> = ({ className, ...props }) => {
	return (
		<DialogPrimitive.Title
			className={cn(
				"text-xl m-0 text-content-primary font-semibold leading-none tracking-tight",
				className,
			)}
			{...props}
		/>
	);
};

export const DialogDescription: React.FC<
	React.ComponentProps<typeof DialogPrimitive.Description>
> = ({ className, ...props }) => {
	return (
		<DialogPrimitive.Description
			className={cn("text-sm text-content-secondary font-medium", className)}
			{...props}
		/>
	);
};
