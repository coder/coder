import type { Chat } from "#/api/typesGenerated";
import {
	isEvictedAttachment,
	type MessageAttachment,
} from "../components/ChatConversation/messageHelpers";

/** Who added an attachment, from the viewer's side, in filter order. */
const overviewAttachmentSources = ["you", "team", "agent"] as const;

export type OverviewAttachmentSource =
	(typeof overviewAttachmentSources)[number];

export type OverviewAttachment = MessageAttachment & {
	source: OverviewAttachmentSource;
	/** Who added a `team` attachment, when the chat names them. */
	authorName?: string;
};

type OverviewAttachmentChat = Pick<
	Chat,
	"owner_id" | "owner_name" | "owner_username"
>;

/**
 * Sorts an attachment by who added it. A user message without an author
 * predates authorship, when only the chat's owner could post. The chat names
 * its owner only, so another author stays unnamed.
 */
const toOverviewAttachment = (
	attachment: MessageAttachment,
	chat: OverviewAttachmentChat,
	viewerId: string,
): OverviewAttachment => {
	if (attachment.role !== "user") {
		return { ...attachment, source: "agent" };
	}
	const authorId = attachment.createdBy ?? chat.owner_id;
	if (authorId === viewerId) {
		return { ...attachment, source: "you" };
	}
	return {
		...attachment,
		source: "team",
		authorName:
			authorId === chat.owner_id
				? chat.owner_name || chat.owner_username || undefined
				: undefined,
	};
};

/**
 * What the card lists: the attachments whose files are still stored, each
 * with its source.
 */
export const getOverviewAttachments = (
	attachments: readonly MessageAttachment[],
	evictedFileIds: ReadonlySet<string>,
	chat: OverviewAttachmentChat,
	viewerId: string,
): { attachments: OverviewAttachment[]; hasEvictedAttachments: boolean } => {
	const stored = attachments.filter(
		(attachment) => !isEvictedAttachment(attachment, evictedFileIds),
	);
	return {
		attachments: stored.map((attachment) =>
			toOverviewAttachment(attachment, chat, viewerId),
		),
		hasEvictedAttachments: stored.length < attachments.length,
	};
};

export type OverviewAttachmentFilter = "all" | OverviewAttachmentSource;

export type OverviewAttachmentFilterOption = {
	value: OverviewAttachmentFilter;
	/** How many attachments the choice lists. */
	count: number;
};

/**
 * The filter's choices and the attachments the active one lists. A selected
 * source with no attachments left, or a list from a single source, lists all.
 */
export const filterOverviewAttachments = (
	attachments: readonly OverviewAttachment[],
	selected: OverviewAttachmentFilter,
) => {
	const options: OverviewAttachmentFilterOption[] = [
		{ value: "all", count: attachments.length },
		...overviewAttachmentSources.flatMap((value) => {
			const count = attachments.filter(({ source }) => source === value).length;
			return count > 0 ? [{ value, count }] : [];
		}),
	];
	// "All" and at least two sources.
	const hasMixedSources = options.length > 2;
	const active =
		hasMixedSources && options.some(({ value }) => value === selected)
			? selected
			: "all";
	return {
		hasMixedSources,
		options,
		active,
		attachments:
			active === "all"
				? attachments
				: attachments.filter(({ source }) => source === active),
	};
};
