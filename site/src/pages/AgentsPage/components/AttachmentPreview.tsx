import { cn } from "cn";
import { AlertTriangleIcon, ClipboardPasteIcon, XIcon } from "lucide-react";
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

/** Renders a horizontal strip of attachment thumbnails above the input. */
export const AttachmentPreview: React.FC<{
	attachments: readonly File[];
	onRemove: (attachment: number | File) => void;
	uploadStates?: Map<File, UploadState>;
	previewUrls?: Map<File, string>;
	onPreview: (url: string, trigger: HTMLButtonElement) => void;
	textContents?: Map<File, string>;
	onTextPreview: (
		content: string,
		fileName: string,
		mediaType: string,
		trigger: HTMLButtonElement,
	) => void;
	onInlineText: (file: File, content?: string) => void;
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
	const { previewButtonProps } = useAttachmentGalleryItems();

	if (attachments.length === 0) return null;

	const loadTextAttachmentContent = async (
		content: string | undefined,
		fileId: string | undefined,
	): Promise<string | undefined> => {
		textAttachmentRequest.abort();
		if (content !== undefined || !fileId) {
			return content;
		}
		const controller = textAttachmentRequest.start();
		try {
			const result = await fetchTextAttachmentContent(
				fileId,
				controller.signal,
			);
			if (!textAttachmentRequest.clear(controller)) {
				return undefined;
			}
			if (result.kind === "loaded") {
				return result.content;
			}
			const resultMessage = getTextAttachmentErrorMessage(result);
			if (resultMessage !== null) {
				toast.error(resultMessage);
			}
			return undefined;
		} catch (err) {
			if (!textAttachmentRequest.clear(controller)) {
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

	const handleTextPreview = async (
		file: File,
		fileId: string | undefined,
		trigger: HTMLButtonElement,
	) => {
		const content = await loadTextAttachmentContent(
			textContents?.get(file),
			fileId,
		);
		if (content !== undefined) {
			onTextPreview(content, file.name, file.type, trigger);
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
								<button
									type="button"
									aria-label={`View ${file.name}`}
									className="flex h-16 w-28 flex-col items-start justify-start overflow-hidden rounded-md bg-surface-tertiary p-2 text-left transition-colors hover:bg-surface-quaternary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
									{...previewButtonProps(
										file,
										(trigger) =>
											void handleTextPreview(file, textFileId, trigger),
									)}
								>
									<span className="line-clamp-3 w-full font-mono text-2xs text-content-secondary">
										{formatTextAttachmentPreview(textContent ?? "")}
									</span>
								</button>
							) : (
								<div className="flex size-16 items-center justify-center rounded-md border bg-surface-secondary text-xs text-content-secondary">
									{file.name.split(".").pop()?.toUpperCase() || "FILE"}
								</div>
							)}
							{hasTextAttachment && (
								<button
									type="button"
									onClick={async () => {
										const nextContent = await loadTextAttachmentContent(
											textContent,
											textFileId,
										);
										onInlineText(file, nextContent);
									}}
									className="absolute -bottom-2 -right-2 flex size-6 cursor-pointer items-center justify-center rounded-full bg-surface-primary text-content-secondary opacity-(--actions-opacity) shadow-xs transition-opacity [pointer-events:var(--actions-pointer-events)] hover:bg-surface-secondary hover:text-content-primary"
									aria-label="Paste inline"
								>
									<ClipboardPasteIcon aria-hidden="true" className="size-3.5" />
								</button>
							)}
							{(uploadState?.status === "pending" ||
								uploadState?.status === "processing" ||
								uploadState?.status === "uploading") && (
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
