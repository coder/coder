import { createContext, useContext, useState } from "react";
import { returnFocusTo } from "./useDialogFocusReturn";

type OpenPreview = (trigger: HTMLButtonElement) => void;

// Remote text may not be ready when the user presses an arrow. Only
// replace the current dialog once the destination can actually open.
export type AttachmentPreviewAction =
	| OpenPreview
	| {
			prepare: (signal?: AbortSignal) => Promise<OpenPreview | undefined>;
	  };

type GalleryItem = {
	/** Where the attachment sits in its list. */
	position: number;
	action: AttachmentPreviewAction;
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

	let pending:
		| { target: HTMLButtonElement; controller: AbortController }
		| undefined;

	const neighbor = (trigger: HTMLButtonElement, step: -1 | 1) => {
		const sorted = [...items].sort(([, a], [, b]) => a.position - b.position);
		const index = sorted.findIndex(([button]) => button === trigger);
		if (index < 0 || sorted.length < 2) return undefined;
		return sorted[(index + step + sorted.length) % sorted.length];
	};

	/**
	 * Runs `action.prepare` as the one pending navigation. Resolves to
	 * undefined when the preview cannot open or a later navigation or
	 * close canceled it.
	 */
	const prepare = async (
		target: HTMLButtonElement,
		action: Exclude<AttachmentPreviewAction, OpenPreview>,
	) => {
		const controller = new AbortController();
		pending = { target, controller };
		try {
			const open = await action.prepare(controller.signal);
			return controller.signal.aborted ? undefined : open;
		} finally {
			if (pending?.controller === controller) pending = undefined;
		}
	};

	/** Replaces `trigger`'s preview with `nextTrigger`'s once it is ready. */
	const navigate = async (
		trigger: HTMLButtonElement,
		nextTrigger: HTMLButtonElement,
		action: AttachmentPreviewAction,
		onClose: () => void,
	) => {
		if (pending?.target === nextTrigger) return;
		pending?.controller.abort();
		pending = undefined;
		if (typeof action === "function") {
			onClose();
			action(nextTrigger);
			return;
		}
		const open = await prepare(nextTrigger, action);
		if (!open || !items.has(trigger) || !items.has(nextTrigger)) return;
		onClose();
		open(nextTrigger);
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
		 * focus to `trigger`. Arrow navigation keeps the dialog open until
		 * the next preview is ready, or the user cancels by closing it.
		 */
		dialogProps: (trigger: HTMLButtonElement, onClose: () => void) => ({
			// Each preview remounts the dialog. Fading in its overlay again
			// would expose the page between attachments.
			animateOverlay: false,
			onClose: () => {
				pending?.controller.abort();
				pending = undefined;
				onClose();
			},
			onCloseAutoFocus: (event: Event) => {
				// Radix restores focus asynchronously, by which time the next
				// preview may have taken it.
				if (document.activeElement === document.body) {
					returnFocusTo(trigger)(event);
				}
			},
			onKeyDown: async (event: React.KeyboardEvent<HTMLDivElement>) => {
				if (!isPlainArrowKey(event) || !isDialogKeyTarget(event)) return;
				const next = neighbor(trigger, event.key === "ArrowLeft" ? -1 : 1);
				if (!next) return;
				const [nextTrigger, { action }] = next;
				event.preventDefault();
				event.stopPropagation();
				await navigate(trigger, nextTrigger, action, onClose);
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
		 * Props for the button that previews `file`. The
		 * file takes part in arrow key navigation while the button is mounted.
		 */
		previewButtonProps: (file: object, action: AttachmentPreviewAction) => ({
			ref: (trigger: HTMLButtonElement | null) => {
				const position = order.indexOf(file);
				if (!trigger || position < 0) return;
				return gallery.register(trigger, { position, action });
			},
			onClick: async (event: React.MouseEvent<HTMLButtonElement>) => {
				const trigger = event.currentTarget;
				const open =
					typeof action === "function" ? action : await action.prepare();
				open?.(trigger);
			},
		}),
	};
};
