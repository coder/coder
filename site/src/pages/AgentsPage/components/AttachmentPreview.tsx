import { cn } from "cn";
import { AlertTriangleIcon, ClipboardPasteIcon, XIcon } from "lucide-react";
import { useState } from "react";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useLatestAbortController } from "../hooks/useLatestAbortController";
import { isAbortError, isRasterImageMediaType } from "../utils/chatAttachments";
import {
	fetchTextAttachmentContent,
	formatTextAttachmentPreview,
	getTextAttachmentErrorMessage,
} from "../utils/fetchTextAttachment";
import { useAttachmentGalleryItems } from "./attachmentGallery";

export type UploadState = {
	// "processing" covers any pre-upload client work (e.g. resize),
	// so paste/drop handlers can commit the attachment synchronously
	// without the send gate believing it is ready to dispatch.
	status: "pending" | "processing" | "uploading" | "uploaded" | "error";
	fileId?: string;
	error?: string;
	draftWarning?: string;
};

export const isUploadInProgress = (state: UploadState | undefined): boolean =>
	state?.status === "pending" ||
	state?.status === "processing" ||
	state?.status === "uploading";

/** Renders an image thumbnail from a pre-created preview URL. */
export const ImageThumbnail: React.FC<{
	previewUrl: string;
	alt: string;
	className?: string;
	loading?: React.ComponentProps<"img">["loading"];
	onError?: React.ReactEventHandler<HTMLImageElement>;
}> = ({ previewUrl, alt, className, loading, onError }) => (
	<img
		src={previewUrl}
		alt={alt}
		loading={loading}
		className={cn("size-16 rounded-md border object-cover", className)}
		onError={onError}
	/>
);

/**
 * Returns the loaded text, or shows why it failed to load and returns
 * undefined. Calls `onExpired` when the file no longer exists.
 */
const readTextAttachmentResult = (
	result: Awaited<ReturnType<typeof fetchTextAttachmentContent>>,
	onExpired: () => void,
): string | undefined => {
	if (result.kind === "loaded") {
		return result.content;
	}
	if (result.kind === "expired") {
		onExpired();
		toast.error("Attachment expired");
		return undefined;
	}
	const resultMessage = getTextAttachmentErrorMessage(result);
	if (resultMessage !== null) {
		toast.error(resultMessage);
	}
	return undefined;
};

type TextAttachmentButtonsProps = {
	file: File;
	content: string | undefined;
	fileId: string | undefined;
	/** The file was deleted, so the card can no longer load it. */
	expired: boolean;
	loadContent: (
		content: string | undefined,
		fileId: string | undefined,
		signal?: AbortSignal,
	) => Promise<string | undefined>;
	onTextPreview: (
		content: string,
		fileName: string,
		mediaType: string,
		trigger: HTMLButtonElement,
	) => void;
	onInlineText: (file: File, content?: string) => void;
};

/** Renders a draft text attachment's preview card and its paste-inline action. */
const TextAttachmentButtons: React.FC<TextAttachmentButtonsProps> = ({
	file,
	content,
	fileId,
	expired,
	loadContent,
	onTextPreview,
	onInlineText,
}) => {
	const { previewButtonProps } = useAttachmentGalleryItems();
	return (
		<>
			<button
				type="button"
				aria-disabled={expired || undefined}
				aria-label={expired ? `${file.name} expired` : `View ${file.name}`}
				className="flex h-16 w-28 flex-col items-start justify-start overflow-hidden rounded-md bg-surface-tertiary p-2 text-left transition-colors hover:bg-surface-quaternary aria-disabled:cursor-default aria-disabled:hover:bg-surface-tertiary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
				{...(!expired &&
					previewButtonProps(file, {
						prepare: async (signal) => {
							const loaded = await loadContent(content, fileId, signal);
							if (loaded === undefined) return;
							return (trigger) =>
								onTextPreview(loaded, file.name, file.type, trigger);
						},
					}))}
			>
				<span className="line-clamp-3 w-full font-mono text-2xs text-content-secondary">
					{expired ? "Expired" : formatTextAttachmentPreview(content ?? "")}
				</span>
			</button>
			<button
				type="button"
				aria-disabled={expired || undefined}
				tabIndex={expired ? -1 : undefined}
				onClick={async () => {
					if (expired) return;
					const nextContent = await loadContent(content, fileId);
					onInlineText(file, nextContent);
				}}
				className="absolute -bottom-2 -right-2 flex size-6 cursor-pointer aria-disabled:cursor-default aria-disabled:text-content-disabled items-center justify-center rounded-full bg-surface-primary text-content-secondary opacity-(--actions-opacity) shadow-xs transition-opacity [pointer-events:var(--actions-pointer-events)] hover:bg-surface-secondary hover:text-content-primary"
				aria-label="Paste inline"
			>
				<ClipboardPasteIcon aria-hidden="true" className="size-3.5" />
			</button>
		</>
	);
};

/** Renders a horizontal strip of attachment thumbnails above the input. */
export const AttachmentPreview: React.FC<{
	attachments: readonly File[];
	onRemove: (attachment: number | File) => void;
	uploadStates?: Map<File, UploadState>;
	previewUrls?: Map<File, string>;
	onPreview: (url: string, trigger: HTMLButtonElement) => void;
	textContents?: Map<File, string>;
	onTextPreview: TextAttachmentButtonsProps["onTextPreview"];
	onInlineText: TextAttachmentButtonsProps["onInlineText"];
}> = ({
	attachments,
	onRemove,
	uploadStates,
	previewUrls,
	onPreview,
	textContents,
	onTextPreview,
	onInlineText,
}) => {
	const textAttachmentRequest = useLatestAbortController();
	const [expiredIds, setExpiredIds] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	const { previewButtonProps } = useAttachmentGalleryItems();

	if (attachments.length === 0) return null;

	// A navigation signal can abort a request that is still the latest one.
	const isLatestUnaborted = (controller: AbortController) =>
		textAttachmentRequest.clear(controller) && !controller.signal.aborted;

	const loadTextAttachmentContent = async (
		content: string | undefined,
		fileId: string | undefined,
		navigation?: AbortSignal,
	): Promise<string | undefined> => {
		textAttachmentRequest.abort();
		if (content !== undefined || !fileId) {
			return content;
		}
		const controller = textAttachmentRequest.start(navigation);
		try {
			const result = await fetchTextAttachmentContent(
				fileId,
				controller.signal,
			);
			if (!isLatestUnaborted(controller)) {
				return undefined;
			}
			return readTextAttachmentResult(result, () =>
				setExpiredIds((ids) => new Set(ids).add(fileId)),
			);
		} catch (err) {
			if (!isLatestUnaborted(controller)) {
				return undefined;
			}
			if (isAbortError(err)) {
				return undefined;
			}
			const errorMessage = getTextAttachmentErrorMessage(err);
			if (errorMessage === null) {
				return undefined;
			}
			console.error("Failed to load text attachment:", err);
			toast.error(errorMessage);
			return undefined;
		}
	};

	const draftWarnings = Array.from(
		new Set(
			attachments.flatMap((file) => {
				const warning = uploadStates?.get(file)?.draftWarning;
				return warning ? [warning] : [];
			}),
		),
	);

	return (
		<div className="border-b border-border/50">
			<div className="flex gap-2 overflow-x-auto px-3 py-2">
				{attachments.map((file, index) => {
					const uploadState = uploadStates?.get(file);
					const previewUrl = previewUrls?.get(file) ?? "";
					const textContent = textContents?.get(file);
					const textFileId =
						uploadState?.status === "uploaded" ? uploadState.fileId : undefined;
					const hasTextAttachment =
						file.type === "text/plain" &&
						(textContent !== undefined || textFileId !== undefined);
					return (
						<div
							// Key combines file metadata with index as a fallback for
							// duplicate names. Acceptable for a small, append-only list.
							key={`${file.name}-${file.size}-${file.lastModified}-${index}`}
							// Not `group-focus-within`, which slows WebKit focus changes.
							className="relative [--actions-opacity:0] [--actions-pointer-events:none] hover:[--actions-opacity:1] hover:[--actions-pointer-events:auto] focus-within:[--actions-opacity:1] focus-within:[--actions-pointer-events:auto] [@media(hover:none)]:[--actions-opacity:1] [@media(hover:none)]:[--actions-pointer-events:auto]"
						>
							{isRasterImageMediaType(file.type) && previewUrl ? (
								<button
									type="button"
									className="bg-transparent p-0 cursor-pointer transition-opacity hover:opacity-80"
									{...previewButtonProps(file, (trigger) =>
										onPreview(previewUrl, trigger),
									)}
								>
									<ImageThumbnail previewUrl={previewUrl} alt={file.name} />
								</button>
							) : hasTextAttachment ? (
								<TextAttachmentButtons
									file={file}
									content={textContent}
									fileId={textFileId}
									expired={
										textContent === undefined &&
										textFileId !== undefined &&
										expiredIds.has(textFileId)
									}
									loadContent={loadTextAttachmentContent}
									onTextPreview={onTextPreview}
									onInlineText={onInlineText}
								/>
							) : (
								<div className="flex size-16 items-center justify-center rounded-md border bg-surface-secondary text-xs text-content-secondary">
									{file.name.split(".").pop()?.toUpperCase() || "FILE"}
								</div>
							)}
							{isUploadInProgress(uploadState) && (
								<div className="absolute inset-0 flex items-center justify-center rounded-md bg-overlay">
									<Spinner className="size-5 text-white" loading />
								</div>
							)}
							{uploadState?.status === "error" && (
								<Tooltip>
									<TooltipTrigger asChild>
										<div
											className="absolute inset-0 flex items-center justify-center rounded-md bg-overlay"
											role="img"
											aria-label="Upload error"
										>
											<AlertTriangleIcon className="size-5 text-content-warning" />
										</div>
									</TooltipTrigger>
									<TooltipContent side="top">
										<p className="max-w-xs text-xs">
											{uploadState.error ?? "Upload failed"}
										</p>
									</TooltipContent>
								</Tooltip>
							)}
							<button
								type="button"
								onClick={() => onRemove(file)}
								className="absolute -right-2 -top-2 flex size-6 cursor-pointer items-center justify-center rounded-full bg-surface-primary text-content-secondary opacity-(--actions-opacity) shadow-xs transition-opacity [pointer-events:var(--actions-pointer-events)] hover:bg-surface-secondary hover:text-content-primary"
								aria-label={`Remove ${file.name}`}
							>
								<XIcon aria-hidden="true" className="size-3.5" />
							</button>
						</div>
					);
				})}
			</div>
			{draftWarnings.length > 0 && (
				<div className="space-y-1 px-3 pb-2 text-xs text-content-warning">
					{draftWarnings.map((warning) => (
						<div key={warning} className="flex items-start gap-1.5">
							<AlertTriangleIcon className="mt-0.5 size-3.5 shrink-0" />
							<span>{warning}</span>
						</div>
					))}
				</div>
			)}
		</div>
	);
};
