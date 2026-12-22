import { cn } from "cn";
import { FileIcon } from "lucide-react";
import { useId, useState } from "react";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useIsTruncated } from "../hooks/useIsTruncated";
import { decodeInlineTextAttachment } from "../utils/fetchTextAttachment";
import type { OverviewAttachment } from "../utils/overviewAttachments";
import { useAttachmentGalleryItems } from "./attachmentGallery";
import {
	DownloadOverlay,
	DownloadOverlayIcon,
	downloadRevealClassName,
	fileAttachmentFailureLabels,
	getAttachmentDisplayName,
	getAttachmentDownload,
	isTextPreviewAttachmentMediaType,
} from "./ChatConversation/AttachmentBlocks";
import { AttachmentDownloadLink } from "./ChatConversation/AttachmentDownloadLink";
import {
	getStoredTextFileId,
	TextAttachmentDialog,
	useAttachmentViewer,
	useStoredTextPreview,
} from "./ChatConversation/MessageAttachmentCard";

type ChatOverviewCardAttachmentRowProps = {
	attachment: OverviewAttachment;
	onViewingChange: (open: boolean) => void;
	/** Who added the file. Absent when every attachment has one source. */
	sourceLabel: string | undefined;
	/** The link of a row that downloads its file. */
	downloadRef: React.RefCallback<HTMLAnchorElement>;
};

/** A text file's row opens its preview. Any other file's row downloads it. */
export const ChatOverviewCardAttachmentRow: React.FC<
	ChatOverviewCardAttachmentRowProps
> = (props) => {
	const { file } = props.attachment;
	const storedTextFileId = getStoredTextFileId(file);
	if (storedTextFileId) {
		return <StoredTextAttachmentRow {...props} fileId={storedTextFileId} />;
	}
	if (isTextPreviewAttachmentMediaType(file.media_type) && file.data) {
		return <InlineTextAttachmentRow {...props} data={file.data} />;
	}
	return <AttachmentRow {...props} />;
};

type StoredTextAttachmentRowProps = ChatOverviewCardAttachmentRowProps & {
	fileId: string;
};

const StoredTextAttachmentRow: React.FC<StoredTextAttachmentRowProps> = ({
	fileId,
	...props
}) => {
	const { viewer, content, isExpired, loadError, view } = useStoredTextPreview(
		fileId,
		props.onViewingChange,
	);
	return (
		<>
			<AttachmentRow
				{...props}
				onView={view}
				isExpired={isExpired}
				status={loadError}
			/>
			{viewer.dialogProps && (
				<TextAttachmentDialog
					file={props.attachment.file}
					content={content}
					{...viewer.dialogProps}
				/>
			)}
		</>
	);
};

type InlineTextAttachmentRowProps = ChatOverviewCardAttachmentRowProps & {
	data: string;
};

const InlineTextAttachmentRow: React.FC<InlineTextAttachmentRowProps> = ({
	data,
	...props
}) => {
	const viewer = useAttachmentViewer(props.onViewingChange);
	return (
		<>
			<AttachmentRow {...props} onView={viewer.open} />
			{viewer.dialogProps && (
				<TextAttachmentDialog
					file={props.attachment.file}
					content={decodeInlineTextAttachment(data)}
					{...viewer.dialogProps}
				/>
			)}
		</>
	);
};

type AttachmentRowProps = ChatOverviewCardAttachmentRowProps & {
	/** Opens the file's preview. Without it, the row downloads the file. */
	onView?: (trigger: HTMLButtonElement) => void;
	/**
	 * The file is gone: the row keeps focus but no longer views or downloads
	 * it.
	 */
	isExpired?: boolean;
	/** Why the preview did not open. */
	status?: string | null;
};

const rowControlClassName = cn(
	"flex min-w-0 cursor-pointer text-left text-sm text-content-primary no-underline",
	// The control covers its row, so the whole row takes the pointer.
	"after:absolute after:inset-0 after:rounded-md",
	"focus-visible:outline-hidden focus-visible:after:ring-2 focus-visible:after:ring-content-link",
	"aria-disabled:cursor-default",
);

/**
 * A file's name, who added it, and its download. The tooltip gives the full
 * names when the row cuts either one short.
 */
const AttachmentRow: React.FC<AttachmentRowProps> = ({
	attachment: { file, href },
	sourceLabel,
	downloadRef,
	onView,
	isExpired = false,
	status,
}) => {
	const { isTruncated, observe } = useIsTruncated();
	const { isTruncated: isSourceTruncated, observe: observeSource } =
		useIsTruncated();
	const [tooltipOpen, setTooltipOpen] = useState(false);
	const truncatedSource = isSourceTruncated && sourceLabel;
	const name = getAttachmentDisplayName(file);
	const download = getAttachmentDownload(file, href);

	return (
		<Tooltip
			open={tooltipOpen && (isTruncated || Boolean(truncatedSource))}
			onOpenChange={setTooltipOpen}
		>
			<TooltipTrigger asChild>
				<li
					className={cn(
						"relative flex items-center gap-2 rounded-md px-1.5 py-1",
						!isExpired && "hover:bg-surface-tertiary",
						downloadRevealClassName,
					)}
				>
					<FileIcon
						aria-hidden
						className="size-4 shrink-0 text-content-secondary"
					/>
					<AttachmentRowName
						file={file}
						name={name}
						nameRef={observe}
						download={download}
						downloadRef={downloadRef}
						onView={onView}
						isExpired={isExpired}
						status={status}
					/>
					{sourceLabel && (
						<span
							key={sourceLabel}
							ref={observeSource}
							className="max-w-2/5 shrink-0 text-xs text-content-secondary"
						>
							<span className="block truncate">{sourceLabel}</span>
						</span>
					)}
					<AttachmentRowDownload
						download={download}
						onView={onView}
						isExpired={isExpired}
					/>
				</li>
			</TooltipTrigger>
			<TooltipContent side="left" className="max-w-xs">
				<p className="m-0 break-words">{name}</p>
				{truncatedSource && (
					<p className="m-0 break-words">{truncatedSource}</p>
				)}
			</TooltipContent>
		</Tooltip>
	);
};

type AttachmentDownload = ReturnType<typeof getAttachmentDownload>;

type AttachmentRowNameProps = Pick<
	AttachmentRowProps,
	"downloadRef" | "onView" | "isExpired" | "status"
> & {
	file: OverviewAttachment["file"];
	name: string;
	/** Observes the name, so the row can tell when it is cut short. */
	nameRef: React.RefCallback<HTMLSpanElement>;
	download: AttachmentDownload;
};

/**
 * The control that covers the row: a button that views the file, or a link
 * that downloads it. A status under the name says why the file did not open.
 */
const AttachmentRowName: React.FC<AttachmentRowNameProps> = ({
	file,
	name,
	nameRef,
	download,
	downloadRef,
	onView,
	isExpired,
	status,
}) => {
	const statusId = useId();
	const { previewButtonProps } = useAttachmentGalleryItems();
	const view = isExpired ? undefined : onView;
	const statusText = isExpired ? fileAttachmentFailureLabels.expired : status;
	const text = (
		<span key={name} ref={nameRef} className="flex min-w-0">
			<span className="truncate">{name}</span>
		</span>
	);
	return (
		<span className="flex min-w-0 flex-1 flex-col">
			{onView ? (
				<button
					type="button"
					aria-disabled={isExpired || undefined}
					aria-describedby={statusText ? statusId : undefined}
					{...(view && previewButtonProps(file, view))}
					className={rowControlClassName}
				>
					{text}
				</button>
			) : (
				<AttachmentDownloadLink
					{...download}
					ref={downloadRef}
					className={rowControlClassName}
				>
					{text}
				</AttachmentDownloadLink>
			)}
			{statusText && (
				<span id={statusId} className="text-xs text-content-secondary">
					{statusText}
				</span>
			)}
		</span>
	);
};

type AttachmentRowDownloadProps = Pick<
	AttachmentRowProps,
	"onView" | "isExpired"
> & {
	download: AttachmentDownload;
};

/**
 * Keeps the place of the download while the row has none. The download is in
 * the row's flow, but positioned, so it stays above the control that covers
 * the row. A row that downloads its file shows only the icon.
 */
const AttachmentRowDownload: React.FC<AttachmentRowDownloadProps> = ({
	download,
	onView,
	isExpired,
}) => (
	<span className="flex size-6 shrink-0">
		{onView ? (
			!isExpired && (
				<DownloadOverlay
					{...download}
					className="relative right-auto top-auto"
				/>
			)
		) : (
			<DownloadOverlayIcon className="relative right-auto top-auto" />
		)}
	</span>
);
