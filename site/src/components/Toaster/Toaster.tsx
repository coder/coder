import { cn } from "cn";
import {
	CheckIcon,
	InfoIcon,
	OctagonXIcon,
	TriangleAlertIcon,
	XIcon,
} from "lucide-react";
import type { Dialog as DialogPrimitive } from "radix-ui";
import {
	Toaster as Sonner,
	type ToasterProps as SonnerProps,
	useSonner,
} from "sonner";
import { Spinner } from "#/components/Spinner/Spinner";

type SeverityIconProps = { icon: React.ReactNode; label: string };

// Lucide icons are aria-hidden, so the severity needs its own text.
const SeverityIcon = ({ icon, label }: SeverityIconProps) => (
	<>
		{icon}
		<span className="sr-only">{label}: </span>
	</>
);

type PointerDownOutsideHandler = React.ComponentProps<
	typeof DialogPrimitive.Content
>["onPointerDownOutside"];

/**
 * Wraps a modal layer's pointer-down-outside handler so a press on a toast,
 * which renders outside the layer but stays interactive above it, does not
 * dismiss the layer.
 */
export const ignoreToastPointerDown =
	(handler: PointerDownOutsideHandler): PointerDownOutsideHandler =>
	(event) => {
		handler?.(event);
		const { target } = event.detail.originalEvent;
		if (target instanceof Element && target.closest("[data-sonner-toaster]")) {
			event.preventDefault();
		}
	};

export const Toaster = ({ ...props }: SonnerProps) => {
	const { toasts } = useSonner();
	return (
		// Modal dialogs block wheel and touch scrolling at the document, so stop
		// those events here to keep a toast taller than the viewport scrollable.
		<div
			className="contents"
			onWheel={(event) => event.stopPropagation()}
			onTouchMove={(event) => event.stopPropagation()}
		>
			<Sonner
				// Without toasts, an unnamed section stays a live region and exposes
				// no landmark for screen readers to land on.
				customAriaLabel={toasts.length === 0 ? "" : undefined}
				icons={{
					success: (
						<SeverityIcon
							icon={<CheckIcon className="text-content-success" />}
							label="Success"
						/>
					),
					info: (
						<SeverityIcon
							icon={<InfoIcon className="text-content-primary" />}
							label="Info"
						/>
					),
					warning: (
						<SeverityIcon
							icon={<TriangleAlertIcon className="text-border-warning" />}
							label="Warning"
						/>
					),
					error: (
						<SeverityIcon
							icon={<OctagonXIcon className="text-content-destructive" />}
							label="Error"
						/>
					),
					loading: <Spinner size="sm" loading />,
					close: <XIcon className="size-icon-sm" />,
				}}
				toastOptions={{
					unstyled: true,
					closeButton: true,
					classNames: {
						toast: cn(
							"bg-surface-secondary text-content-secondary border text-sm p-3 pr-12",
							"shadow-sm rounded-md grid grid-cols-[auto_1fr] w-96 gap-2",
							// A toast taller than a zoomed-in viewport scrolls instead of being
							// clipped, and stays usable while a modal blocks pointer events.
							// Sonner offsets toasts 24px from the edges, or 16px below 600px.
							"max-h-[calc(100dvh-3rem)] max-[600px]:max-h-[calc(100dvh-2rem)]",
							"overflow-y-auto pointer-events-auto",
							"data-[expanded=false]:data-[front=false]:overflow-hidden",
							"[&[data-expanded=false][data-front=false]>*]:opacity-0",
						),
						title: "text-content-primary",
						description: "mt-1",
						icon: "pt-1 [&_svg]:size-icon-sm flex flex-col",
						actionButton: cn(
							"border bg-transparent text-xs rounded-md cursor-pointer",
							"flex items-center gap-2 mt-1 py-1.5 px-2 col-start-2 justify-self-start",
							"[&_svg]:size-icon-xs [&_span]:text-xs text-content-primary",
						),
						closeButton:
							"absolute top-4 right-3 bg-transparent border-none p-0 text-content-primary",
						// Loading styles require a bit more love, the icon doesn't render inline.
						loader: "left-5! top-7! -translate-x-[none]!",
						loading: "pl-[30px]!",
					},
				}}
				{...props}
			/>
		</div>
	);
};
