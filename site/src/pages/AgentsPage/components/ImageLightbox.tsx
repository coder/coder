import { cn } from "cn";
import { ScanIcon, ZoomInIcon, ZoomOutIcon } from "lucide-react";
import { useRef, useState } from "react";
import {
	type ReactZoomPanPinchContentRef,
	TransformComponent,
	TransformWrapper,
} from "react-zoom-pan-pinch";
import { Button } from "#/components/Button/Button";
import { Kbd } from "#/components/Kbd/Kbd";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { Lightbox } from "./Lightbox";

type ImageLightboxProps = {
	src: string;
	onClose: () => void;
	onCloseAutoFocus?: (event: Event) => void;
	onKeyDown?: React.KeyboardEventHandler<HTMLDivElement>;
	animateOverlay?: boolean;
};

const ZOOM_FACTOR = 1.5;
const PAN_STEP = 100;

// The keyboard and toolbar controls apply at once: each step is relative to
// the current transform, and a step taken during an animation would start
// from a midpoint, so quick presses would move less than they should.
const zoomIn = (controls: ReactZoomPanPinchContentRef) =>
	controls.zoomIn(controls.instance.state.scale * (ZOOM_FACTOR - 1), 0);

const zoomOut = (controls: ReactZoomPanPinchContentRef) =>
	controls.zoomOut(controls.instance.state.scale * (1 - 1 / ZOOM_FACTOR), 0);

const fitToScreen = (controls: ReactZoomPanPinchContentRef) =>
	controls.resetTransform(0);

const arrowPanOffset = (key: string): [number, number] | undefined => {
	switch (key) {
		case "ArrowLeft":
			return [PAN_STEP, 0];
		case "ArrowRight":
			return [-PAN_STEP, 0];
		case "ArrowUp":
			return [0, PAN_STEP];
		case "ArrowDown":
			return [0, -PAN_STEP];
		default:
			return undefined;
	}
};

/**
 * Handles the zoom shortcuts, and the arrow keys while zoomed in, where they
 * pan instead of moving to another attachment. Returns whether it did.
 */
const handleZoomKey = (
	controls: ReactZoomPanPinchContentRef,
	key: string,
	zoomed: boolean,
): boolean => {
	switch (key) {
		case "+":
		case "=":
			zoomIn(controls);
			return true;
		case "-":
		case "_":
			zoomOut(controls);
			return true;
		case "0":
			fitToScreen(controls);
			return true;
	}
	const offset = zoomed ? arrowPanOffset(key) : undefined;
	if (!offset) return false;
	controls.panBy(...offset, 0);
	return true;
};

/**
 * Keeps focus on the dialog so a screen reader announces the preview rather
 * than the first zoom control.
 */
const focusDialog = (event: Event) => {
	event.preventDefault();
	if (event.currentTarget instanceof HTMLElement) {
		event.currentTarget.focus();
	}
};

/**
 * Previews an image in a lightbox that the user can zoom and pan with the
 * wheel, a pinch, a drag, double-click, the toolbar, or the keyboard.
 */
export const ImageLightbox: React.FC<ImageLightboxProps> = ({
	src,
	onKeyDown,
	...dialogProps
}) => {
	const zoomRef = useRef<ReactZoomPanPinchContentRef>(null);
	const [zoomed, setZoomed] = useState(false);

	const handleKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
		const controls = zoomRef.current;
		if (
			controls &&
			!event.altKey &&
			!event.ctrlKey &&
			!event.metaKey &&
			handleZoomKey(controls, event.key, zoomed)
		) {
			event.preventDefault();
			return;
		}
		onKeyDown?.(event);
	};

	return (
		<Lightbox
			title="Image preview"
			{...dialogProps}
			onOpenAutoFocus={focusDialog}
			onKeyDown={handleKeyDown}
			// Only the image and the toolbar take the pointer, so a click beside
			// the image reaches the overlay. Important beats Radix's inline style.
			className="pointer-events-none!"
		>
			{/* The frame fills the lightbox bounds so a zoomed image can use them. */}
			<div className="flex h-[85vh] w-[90vw] flex-col items-center gap-2">
				<TransformWrapper
					ref={zoomRef}
					// A full-page screenshot fits at a small fraction of its actual
					// size, so the cap is well past the library's 8.
					maxScale={16}
					centerOnInit
					centerZoomedOut
					doubleClick={{ mode: "toggle", step: 1 }}
					panning={{ allowRightClickPan: false }}
					onTransform={(_, { scale }) => setZoomed(scale > 1.001)}
				>
					<TransformComponent
						wrapperStyle={{ width: "100%", flex: "1 1 0", minHeight: 0 }}
						contentClass={cn(
							"pointer-events-auto",
							zoomed && "cursor-grab active:cursor-grabbing",
						)}
					>
						<img
							src={src}
							alt="Attachment preview"
							draggable={false}
							// The library turns pointer events off on images, which would
							// drop the browser's image context menu (copy, save).
							style={{ pointerEvents: "auto" }}
							className="max-h-[calc(85vh-3.5rem)] max-w-[90vw] rounded object-contain"
						/>
					</TransformComponent>
				</TransformWrapper>
				<div className="pointer-events-auto flex items-center gap-1 rounded-lg border bg-surface-primary p-1 shadow-md">
					<ZoomButton
						label="Zoom out"
						shortcut="-"
						unavailable={!zoomed}
						onClick={() => zoomRef.current && zoomOut(zoomRef.current)}
					>
						<ZoomOutIcon />
					</ZoomButton>
					<ZoomButton
						label="Zoom in"
						shortcut="+"
						ariaKeyShortcuts="Plus"
						onClick={() => zoomRef.current && zoomIn(zoomRef.current)}
					>
						<ZoomInIcon />
					</ZoomButton>
					<ZoomButton
						label="Fit to screen"
						shortcut="0"
						unavailable={!zoomed}
						onClick={() => zoomRef.current && fitToScreen(zoomRef.current)}
					>
						<ScanIcon />
					</ZoomButton>
				</div>
			</div>
		</Lightbox>
	);
};

type ZoomButtonProps = {
	label: string;
	shortcut: string;
	/** Defaults to `shortcut`; ARIA spells some keys out, such as Plus. */
	ariaKeyShortcuts?: string;
	/** Marked with aria-disabled rather than disabled, so focus stays put. */
	unavailable?: boolean;
	onClick: () => void;
	children: React.ReactNode;
};

const ZoomButton: React.FC<ZoomButtonProps> = ({
	label,
	shortcut,
	ariaKeyShortcuts = shortcut,
	unavailable,
	onClick,
	children,
}) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<Button
				variant="subtle"
				size="icon"
				aria-label={label}
				aria-keyshortcuts={ariaKeyShortcuts}
				aria-disabled={unavailable || undefined}
				onClick={unavailable ? undefined : onClick}
			>
				{children}
			</Button>
		</TooltipTrigger>
		<TooltipContent>
			{label} <Kbd>{shortcut}</Kbd>
		</TooltipContent>
	</Tooltip>
);
