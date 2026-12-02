import { FolderIcon } from "lucide-react";
import { useId, useState } from "react";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";

export const usePinnedChatProjectNote = (
	note: string | undefined,
	dragDescribedBy: string | undefined,
) => {
	const noteId = useId();
	const [isNoteOpenFromFocus, setIsNoteOpenFromFocus] = useState(false);
	const linkProps: React.ComponentProps<"a"> = note
		? {
				"aria-describedby": [noteId, dragDescribedBy].filter(Boolean).join(" "),
				onFocus: (event) =>
					setIsNoteOpenFromFocus(event.currentTarget.matches(":focus-visible")),
				onBlur: () => setIsNoteOpenFromFocus(false),
				onKeyDown: (event) => {
					if (event.key === "Escape") {
						setIsNoteOpenFromFocus(false);
					}
				},
			}
		: { "aria-describedby": dragDescribedBy };
	return { noteId, isNoteOpenFromFocus, linkProps };
};

type PinnedChatProjectIconProps = {
	readonly noteId: string;
	readonly note: string;
	readonly isOpenFromLinkFocus: boolean;
};

export const PinnedChatProjectIcon: React.FC<PinnedChatProjectIconProps> = ({
	noteId,
	note,
	isOpenFromLinkFocus,
}) => {
	const [isHoverOpen, setIsHoverOpen] = useState(false);
	return (
		<Tooltip
			open={isHoverOpen || isOpenFromLinkFocus}
			onOpenChange={setIsHoverOpen}
		>
			<TooltipTrigger asChild>
				<span className="my-1 flex h-6 shrink-0 items-center">
					<FolderIcon
						aria-hidden="true"
						className="size-3 text-content-secondary"
					/>
					<span id={noteId} hidden>
						{note}
					</span>
				</span>
			</TooltipTrigger>
			<TooltipContent side="bottom">{note}</TooltipContent>
		</Tooltip>
	);
};
