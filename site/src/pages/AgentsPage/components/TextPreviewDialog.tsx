import { Dialog, DialogContent, DialogTitle } from "#/components/Dialog/Dialog";
import { Loader } from "#/components/Loader/Loader";
import { Response } from "./ChatElements/Response";
import { LightboxHost } from "./LightboxHost";

type TextPreviewDialogProps = {
	/** Undefined while the text loads. */
	content: string | undefined;
	fileName?: string;
	/** Explicit media type for the attachment, if known. */
	mediaType?: string;
	onClose: () => void;
	/**
	 * Radix focuses the dialog's Trigger after this runs unless it calls
	 * event.preventDefault(), and this dialog has no Trigger, so focus would
	 * otherwise fall to the page body.
	 */
	onCloseAutoFocus?: (event: Event) => void;
	onKeyDown?: React.KeyboardEventHandler<HTMLDivElement>;
	animateOverlay?: boolean;
};

/**
 * Returns true when the attachment should render as Markdown rather than as
 * a monospaced code block. We trust an explicit `text/markdown` media type
 * when available and otherwise fall back to the file extension, which is
 * how attached `.md` files arrive from the OS file picker.
 */
const isMarkdownPreview = (
	fileName: string | undefined,
	mediaType: string | undefined,
): boolean => {
	if (mediaType === "text/markdown") {
		return true;
	}
	if (!fileName) {
		return false;
	}
	const lower = fileName.toLowerCase();
	return lower.endsWith(".md") || lower.endsWith(".markdown");
};

export const TextPreviewDialog: React.FC<TextPreviewDialogProps> = ({
	content,
	fileName,
	mediaType,
	onClose,
	onCloseAutoFocus,
	onKeyDown,
	animateOverlay,
}) => {
	const renderAsMarkdown = isMarkdownPreview(fileName, mediaType);

	return (
		<Dialog open onOpenChange={(open) => !open && onClose()}>
			<DialogContent
				animateOverlay={animateOverlay}
				className="max-h-[85vh] max-w-[90vw] w-full sm:w-fit sm:min-w-100 flex flex-col gap-0 p-0"
				aria-describedby={undefined}
				onCloseAutoFocus={onCloseAutoFocus}
				onKeyDown={onKeyDown}
			>
				<DialogTitle className="px-4 py-3 border-b text-sm font-medium">
					{fileName ?? "Pasted text"}
				</DialogTitle>
				<div className="overflow-auto p-4 max-h-[calc(85vh-3rem)]">
					{content === undefined ? (
						<Loader size="sm" label="Loading file" className="p-0" />
					) : renderAsMarkdown ? (
						// Reuse the same Markdown renderer used for chat messages
						// so attached markdown previews look consistent with the
						// rest of the conversation.
						<LightboxHost>
							{/* This dialog may fill its opener's one lightbox slot. */}
							<Response className="max-w-3xl">{content}</Response>
						</LightboxHost>
					) : (
						<pre className="whitespace-pre-wrap wrap-break-word text-sm text-content-primary font-mono">
							{content}
						</pre>
					)}
				</div>
			</DialogContent>
		</Dialog>
	);
};
