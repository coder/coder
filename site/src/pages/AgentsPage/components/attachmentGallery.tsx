import { createContext, useContext, useState } from "react";
import { returnFocusTo } from "./useDialogFocusReturn";

type OpenPreview = (trigger: HTMLButtonElement) => void;

type GalleryItem = {
	/** Where the attachment sits in its list. */
	position: number;
	open: OpenPreview;
};

const scrollsHorizontally = (element: Element) => {
	const { overflowX } = getComputedStyle(element);
	return (
		(overflowX === "auto" || overflowX === "scroll") &&
		element.scrollWidth > element.clientWidth
	);
};

const isPlainArrowKey = (event: React.KeyboardEvent) =>
	(event.key === "ArrowLeft" || event.key === "ArrowRight") &&
	!event.defaultPrevented &&
	!event.altKey &&
	!event.ctrlKey &&
	!event.metaKey &&
	!event.shiftKey;

/**
 * False for a key press React bubbles up from a lightbox portaled out of the
 * dialog, and for one inside a horizontally scrolling element, such as a wide
 * code block, which the arrow keys scroll.
 */
const isDialogKeyTarget = (event: React.KeyboardEvent<HTMLDivElement>) => {
	if (
		!(event.target instanceof Element) ||
		!event.currentTarget.contains(event.target)
	) {
		return false;
	}
	for (
		let element: Element | null = event.target;
		element && event.currentTarget.contains(element);
		element = element.parentElement
	) {
		if (scrollsHorizontally(element)) return false;
	}
	return true;
};

const createAttachmentGallery = () => {
	const items = new Map<HTMLButtonElement, GalleryItem>();

	const neighbor = (trigger: HTMLButtonElement, step: -1 | 1) => {
		const sorted = [...items].sort(([, a], [, b]) => a.position - b.position);
		const index = sorted.findIndex(([button]) => button === trigger);
		if (index < 0 || sorted.length < 2) return undefined;
		return sorted[(index + step + sorted.length) % sorted.length];
	};

	return {
		/** Adds a preview button until the returned cleanup runs. */
		register: (trigger: HTMLButtonElement, item: GalleryItem) => {
			items.set(trigger, item);
			return () => {
				items.delete(trigger);
			};
		},
		/**
		 * Props for the preview dialog that `trigger` opened. Closing returns
		 * focus to `trigger`, and the left and right arrow keys close the
		 * dialog and open the previous or next attachment's preview.
		 */
		dialogProps: (trigger: HTMLButtonElement, onClose: () => void) => ({
			onClose,
			onCloseAutoFocus: (event: Event) => {
				// Radix restores focus asynchronously, by which time the next
				// preview may have taken it.
				if (document.activeElement === document.body) {
					returnFocusTo(trigger)(event);
				}
			},
			onKeyDown: (event: React.KeyboardEvent<HTMLDivElement>) => {
				if (!isPlainArrowKey(event) || !isDialogKeyTarget(event)) return;
				const next = neighbor(trigger, event.key === "ArrowLeft" ? -1 : 1);
				if (!next) return;
				const [nextTrigger, { open }] = next;
				event.preventDefault();
				event.stopPropagation();
				onClose();
				open(nextTrigger);
			},
		}),
	};
};

export type AttachmentGallery = ReturnType<typeof createAttachmentGallery>;

export type AttachmentDialogProps = ReturnType<
	AttachmentGallery["dialogProps"]
>;

type AttachmentGalleryContextValue = {
	gallery: AttachmentGallery;
	order: readonly object[];
};

// Outside a provider nothing is in `order`, so no button registers and the
// arrow keys do nothing.
const AttachmentGalleryContext = createContext<AttachmentGalleryContextValue>({
	gallery: createAttachmentGallery(),
	order: [],
});

/**
 * A list of attachments whose previews the arrow keys move between, for an
 * owner that renders the preview dialogs itself, outside the list. The owner
 * passes it to the list's {@link AttachmentGalleryProvider}.
 */
export const useAttachmentGallery = (): AttachmentGallery =>
	useState(createAttachmentGallery)[0];

type AttachmentGalleryProviderProps = {
	/** Omitted when the attachments render their own preview dialogs. */
	gallery?: AttachmentGallery;
	/**
	 * The list's entries in the order it shows them. An attachment's entry
	 * is its file, and entries that are not files are ignored.
	 */
	order: readonly object[];
	children: React.ReactNode;
};

/** Lets the arrow keys move between the previews of the attachments inside. */
export const AttachmentGalleryProvider: React.FC<
	AttachmentGalleryProviderProps
> = ({ gallery, order, children }) => {
	const ownGallery = useAttachmentGallery();
	return (
		<AttachmentGalleryContext value={{ gallery: gallery ?? ownGallery, order }}>
			{children}
		</AttachmentGalleryContext>
	);
};

/** For the preview buttons and dialogs rendered inside a gallery. */
export const useAttachmentGalleryItems = () => {
	const { gallery, order } = useContext(AttachmentGalleryContext);
	return {
		dialogProps: gallery.dialogProps,
		/**
		 * Props for the button that previews `file` by calling `open`. The
		 * file takes part in arrow key navigation while the button is mounted.
		 */
		previewButtonProps: (file: object, open: OpenPreview) => ({
			ref: (trigger: HTMLButtonElement | null) => {
				const position = order.indexOf(file);
				if (!trigger || position < 0) return;
				return gallery.register(trigger, { position, open });
			},
			onClick: (event: React.MouseEvent<HTMLButtonElement>) =>
				open(event.currentTarget),
		}),
	};
};
