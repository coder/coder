import { cn } from "cn";
import { ListFilterIcon } from "lucide-react";
import { useRef, useState } from "react";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuRadioGroup,
	DropdownMenuRadioItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import type { EarlierAttachmentsRequest } from "../hooks/useChatAttachments";
import { isRasterImageMediaType } from "../utils/chatAttachments";
import {
	filterOverviewAttachments,
	type OverviewAttachment,
	type OverviewAttachmentFilter,
	type OverviewAttachmentFilterOption,
} from "../utils/overviewAttachments";
import { ImageThumbnail } from "./AttachmentPreview";
import {
	AttachmentGalleryProvider,
	useAttachmentGalleryItems,
} from "./attachmentGallery";
import {
	DownloadOverlay,
	downloadRevealClassName,
	getAttachmentDisplayName,
	getAttachmentDownload,
} from "./ChatConversation/AttachmentBlocks";
import { useAttachmentViewer } from "./ChatConversation/MessageAttachmentCard";
import { ChatOverviewCardAttachmentRow } from "./ChatOverviewCardAttachmentRow";
import {
	ChatOverviewCardRowsToggle,
	ChatOverviewCardSection,
	type ChatOverviewCardSectionProps,
	OVERVIEW_MAX_LIST_ROWS,
} from "./ChatOverviewCardSection";
import { ImageLightbox } from "./ImageLightbox";
import { OverviewErrorAlert } from "./OverviewErrorAlert";

/** Two rows of the gallery. */
const OVERVIEW_MAX_THUMBNAILS = 6;

const sourceFilterLabels: Record<OverviewAttachmentFilter, string> = {
	all: "All",
	you: "You",
	team: "Team",
	agent: "Agent",
};

const getSourceLabel = ({ source, authorName }: OverviewAttachment): string => {
	switch (source) {
		case "you":
			return "Added by you";
		case "agent":
			return "Created by agent";
		case "team":
			return `Added by ${authorName ?? "a teammate"}`;
	}
};

const formatAttachmentCount = (count: number): string =>
	`${count.toLocaleString("en-US")} ${count === 1 ? "attachment" : "attachments"}`;

const capRows = <T,>(items: readonly T[], max: number, showAll: boolean) =>
	showAll ? items : items.slice(0, max);

/**
 * Where the open preview's attachment is: gone from the list, past the caps
 * of the rows shown, or within them.
 */
const getPreviewPlace = (
	previewKey: string | null,
	images: readonly OverviewAttachment[],
	files: readonly OverviewAttachment[],
): "none" | "removed" | "capped" | "shown" => {
	if (previewKey === null) {
		return "none";
	}
	const imageIndex = images.findIndex(({ key }) => key === previewKey);
	const fileIndex = files.findIndex(({ key }) => key === previewKey);
	if (imageIndex < 0 && fileIndex < 0) {
		return "removed";
	}
	return imageIndex >= OVERVIEW_MAX_THUMBNAILS ||
		fileIndex >= OVERVIEW_MAX_LIST_ROWS
		? "capped"
		: "shown";
};

/** The parts of the earlier attachments' request that the section shows. */
export type OverviewEarlierAttachmentsRequest = Pick<
	EarlierAttachmentsRequest,
	"isLoading" | "error" | "isRetrying" | "retry"
>;

/** The earlier attachments have loaded, so the list has every file. */
const isListComplete = (request?: OverviewEarlierAttachmentsRequest) =>
	!request?.isLoading && !request?.error;

type ChatOverviewCardAttachmentsProps = Omit<
	ChatOverviewCardSectionProps,
	"title" | "detail" | "actions" | "children"
> & {
	/** The files still stored for the chat, newest first. */
	attachments: readonly OverviewAttachment[];
	/** The chat's attachment limit has removed some of its earlier files. */
	hasEvictedAttachments: boolean;
	/** A failed request shows its error and a retry. */
	earlierAttachmentsRequest?: OverviewEarlierAttachmentsRequest;
};

/**
 * The chat's attachments: a gallery of its images, then a row for each other
 * file. Attachments from more than one source say who added them and get a
 * filter by source. Once the list is complete, the heading counts every
 * attachment, whatever the filter, and the filter counts each source's.
 */
export const ChatOverviewCardAttachments: React.FC<
	ChatOverviewCardAttachmentsProps
> = ({
	attachments,
	hasEvictedAttachments,
	earlierAttachmentsRequest,
	...sectionProps
}) => {
	const [selectedFilter, setSelectedFilter] =
		useState<OverviewAttachmentFilter>("all");
	const [showAll, setShowAll] = useState(false);
	const [previewKey, setPreviewKey] = useState<string | null>(null);
	const [failedImageKeys, setFailedImageKeys] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	// The failed image that held the focus, until its file row takes it.
	const focusPendingKey = useRef<string | null>(null);

	const filter = filterOverviewAttachments(attachments, selectedFilter);
	if (filter.active !== selectedFilter) {
		setSelectedFilter(filter.active);
	}

	// An image that fails to load joins the files, where it can be downloaded.
	const isGalleryImage = ({ key, file }: OverviewAttachment) =>
		isRasterImageMediaType(file.media_type) && !failedImageKeys.has(key);
	const images = filter.attachments.filter(isGalleryImage);
	const files = filter.attachments.filter(
		(attachment) => !isGalleryImage(attachment),
	);
	const shownImages = capRows(images, OVERVIEW_MAX_THUMBNAILS, showAll);
	const shownFiles = capRows(files, OVERVIEW_MAX_LIST_ROWS, showAll);
	const hiddenCount =
		Math.max(images.length - OVERVIEW_MAX_THUMBNAILS, 0) +
		Math.max(files.length - OVERVIEW_MAX_LIST_ROWS, 0);

	// A live update can push the open preview's row past the cap. Keep
	// the row mounted so the dialog stays open and can return focus.
	const previewPlace = getPreviewPlace(previewKey, images, files);
	if (previewPlace === "removed") {
		setPreviewKey(null);
	}
	if (previewPlace === "capped" && !showAll) {
		setShowAll(true);
	}

	const handleViewingChange = (key: string, open: boolean) => {
		if (open) {
			setPreviewKey(key);
			return;
		}
		// A previous text request can fail after another preview opens.
		setPreviewKey((current) => (current === key ? null : current));
	};

	const isComplete = isListComplete(earlierAttachmentsRequest);

	const handleImageError = (key: string, hadFocus: boolean) => {
		handleViewingChange(key, false);
		if (hadFocus) {
			focusPendingKey.current = key;
			// The row that takes the focus can fall past the cap.
			const rowIndex = filter.attachments
				.filter((other) => other.key === key || !isGalleryImage(other))
				.findIndex((other) => other.key === key);
			setShowAll((current) => current || rowIndex >= OVERVIEW_MAX_LIST_ROWS);
		}
		setFailedImageKeys((keys) => new Set([...keys, key]));
	};

	return (
		<ChatOverviewCardSection
			{...sectionProps}
			title={isComplete ? formatAttachmentCount(attachments.length) : undefined}
			actions={
				filter.hasMixedSources && !sectionProps.collapsed ? (
					<SourceFilterMenu
						value={filter.active}
						options={filter.options}
						showCounts={isComplete}
						onChange={setSelectedFilter}
					/>
				) : undefined
			}
		>
			<AttachmentGalleryProvider
				order={[...shownImages, ...shownFiles].map(({ file }) => file)}
			>
				{images.length > 0 && (
					<ul
						aria-label="Images"
						className="grid grid-cols-3 gap-1.5 px-1.5 py-1"
					>
						{shownImages.map((attachment) => (
							<AttachmentThumbnail
								showSource={filter.hasMixedSources}
								key={attachment.key}
								attachment={attachment}
								onViewingChange={(open) =>
									handleViewingChange(attachment.key, open)
								}
								onError={(hadFocus) =>
									handleImageError(attachment.key, hadFocus)
								}
							/>
						))}
					</ul>
				)}
				{files.length > 0 && (
					<ul aria-label="Files" className="flex flex-col">
						{shownFiles.map((attachment) => (
							<ChatOverviewCardAttachmentRow
								key={attachment.key}
								attachment={attachment}
								onViewingChange={(open) =>
									handleViewingChange(attachment.key, open)
								}
								sourceLabel={
									filter.hasMixedSources
										? getSourceLabel(attachment)
										: undefined
								}
								downloadRef={(link) => {
									if (link && focusPendingKey.current === attachment.key) {
										focusPendingKey.current = null;
										link.focus();
									}
								}}
							/>
						))}
					</ul>
				)}
			</AttachmentGalleryProvider>
			{hiddenCount > 0 && (
				<ChatOverviewCardRowsToggle
					section={sectionProps.section}
					hiddenCount={hiddenCount}
					showAll={showAll}
					onToggle={() => setShowAll(!showAll)}
				/>
			)}
			<AttachmentsNotes
				hasEvictedAttachments={hasEvictedAttachments}
				earlierAttachmentsRequest={earlierAttachmentsRequest}
			/>
		</ChatOverviewCardSection>
	);
};

type AttachmentsNotesProps = Pick<
	ChatOverviewCardAttachmentsProps,
	"hasEvictedAttachments" | "earlierAttachmentsRequest"
>;

/** Says when the list leaves out files, and why. */
const AttachmentsNotes: React.FC<AttachmentsNotesProps> = ({
	hasEvictedAttachments,
	earlierAttachmentsRequest,
}) => (
	<>
		{hasEvictedAttachments && (
			<p className="m-0 px-1.5 py-1 text-xs text-content-secondary">
				Older attachments are removed.
			</p>
		)}
		{earlierAttachmentsRequest?.error ? (
			<OverviewErrorAlert
				error="Failed to get attachments"
				className="mt-1"
				isRetrying={earlierAttachmentsRequest.isRetrying}
				onRetry={earlierAttachmentsRequest.retry}
			/>
		) : null}
	</>
);

type SourceFilterMenuProps = {
	value: OverviewAttachmentFilter;
	options: readonly OverviewAttachmentFilterOption[];
	/** Off while the list is incomplete, when the counts would be too low. */
	showCounts: boolean;
	onChange: (value: OverviewAttachmentFilter) => void;
};

const SourceFilterMenu: React.FC<SourceFilterMenuProps> = ({
	value,
	options,
	showCounts,
	onChange,
}) => (
	<DropdownMenu>
		<DropdownMenuTrigger asChild>
			<Button
				variant="subtle"
				size="sm"
				aria-label={`Filter attachments: ${sourceFilterLabels[value]}`}
				className="h-6 min-w-0 px-1.5"
			>
				<ListFilterIcon aria-hidden />
				{sourceFilterLabels[value]}
			</Button>
		</DropdownMenuTrigger>
		<DropdownMenuContent align="end">
			<DropdownMenuRadioGroup
				value={value}
				onValueChange={(selected) => {
					const option = options.find((option) => option.value === selected);
					if (option) {
						onChange(option.value);
					}
				}}
			>
				{options.map((option) => (
					<DropdownMenuRadioItem
						key={option.value}
						value={option.value}
						className="gap-4"
					>
						{sourceFilterLabels[option.value]}
						{showCounts && (
							<span className="ml-auto tabular-nums text-content-secondary">
								{option.count.toLocaleString("en-US")}
							</span>
						)}
					</DropdownMenuRadioItem>
				))}
			</DropdownMenuRadioGroup>
		</DropdownMenuContent>
	</DropdownMenu>
);

type AttachmentThumbnailProps = {
	showSource: boolean;
	attachment: OverviewAttachment;
	onViewingChange: (open: boolean) => void;
	/**
	 * The image did not load, so the lightbox would show it broken too.
	 * `hadFocus` says the focus was on the thumbnail, its download or in its
	 * lightbox.
	 */
	onError: (hadFocus: boolean) => void;
};

/**
 * An image that opens in the lightbox. Its name is not shown, so a tooltip
 * always gives it.
 */
const AttachmentThumbnail: React.FC<AttachmentThumbnailProps> = ({
	attachment,
	showSource,
	onViewingChange,
	onError,
}) => {
	const viewer = useAttachmentViewer(onViewingChange);
	const itemRef = useRef<HTMLLIElement>(null);
	const { previewButtonProps } = useAttachmentGalleryItems();
	const { file, href, source } = attachment;
	const name = getAttachmentDisplayName(file);
	return (
		<li
			ref={itemRef}
			className={cn("relative aspect-square", downloadRevealClassName)}
		>
			<Tooltip>
				<TooltipTrigger asChild>
					<button
						type="button"
						aria-label={
							showSource
								? `View ${name}, ${sourceFilterLabels[source]}`
								: `View ${name}`
						}
						{...previewButtonProps(file, viewer.open)}
						className={cn(
							"block size-full cursor-pointer overflow-hidden rounded-md border border-border-secondary bg-surface-secondary",
							"hover:border-border focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
						)}
					>
						<ImageThumbnail
							previewUrl={href}
							alt=""
							loading="lazy"
							className="size-full rounded-none border-0"
							onError={() =>
								onError(
									viewer.isViewing ||
										itemRef.current?.contains(document.activeElement) === true,
								)
							}
						/>
						{showSource && (
							<Badge size="sm" asChild className="absolute bottom-1 left-1">
								<span>{sourceFilterLabels[source]}</span>
							</Badge>
						)}
					</button>
				</TooltipTrigger>
				{/* Below, so it does not cover the heading above the first row. */}
				<TooltipContent side="bottom" className="max-w-xs break-words">
					{name}
					{showSource && <div>{getSourceLabel(attachment)}</div>}
				</TooltipContent>
			</Tooltip>
			<DownloadOverlay
				{...getAttachmentDownload(file, href)}
				className="top-auto bottom-1"
			/>
			{viewer.dialogProps && (
				<ImageLightbox src={href} {...viewer.dialogProps} />
			)}
		</li>
	);
};
