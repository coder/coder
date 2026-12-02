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
	const [isLinkFocusVisible, setIsLinkFocusVisible] = useState(false);
	const linkProps: React.ComponentProps<"a"> = note
		? {
				"aria-describedby": [noteId, dragDescribedBy].filter(Boolean).join(" "),
				onFocus: (event) =>
					setIsLinkFocusVisible(event.currentTarget.matches(":focus-visible")),
				onBlur: () => setIsLinkFocusVisible(false),
				onKeyDown: (event) => {
					if (event.key === "Escape") {
						setIsLinkFocusVisible(false);
					}
				},
			}
		: { "aria-describedby": dragDescribedBy };
	return { noteId, isLinkFocusVisible, linkProps };
};

type PinnedChatProjectIconProps = {
	readonly noteId: string;
	readonly note: string;
	readonly isChatLinkFocusVisible: boolean;
};

export const PinnedChatProjectIcon: React.FC<PinnedChatProjectIconProps> = ({
	noteId,
	note,
	isChatLinkFocusVisible,
}) => {
	const [isHoverOpen, setIsHoverOpen] = useState(false);
	return (
		<Tooltip
			open={isHoverOpen || isChatLinkFocusVisible}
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
