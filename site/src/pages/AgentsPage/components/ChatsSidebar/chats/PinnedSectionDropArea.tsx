import { pointerIntersection } from "@dnd-kit/collision";
import {
	useDragDropMonitor,
	useDragOperation,
	useDroppable,
} from "@dnd-kit/react";
import { useState } from "react";
import {
	isPinnedSection,
	movedChatOf,
	type PinnedSectionData,
} from "./projectDrag";

type PinnedSectionDropAreaProps = React.PropsWithChildren<{
	readonly isExpanded: boolean;
	/** Whether the section holds project folders that a drop could reach. */
	readonly hasFolders: boolean;
	readonly onExpand: () => void;
}>;

/**
 * Opens the collapsed Pinned section when a chat is dragged over its header,
 * so that its project folders can take the drop. Until a drag that opened the
 * section ends, the header stays a target that moves nothing, so the drag
 * keeps its target while the folders appear.
 */
export const PinnedSectionDropArea: React.FC<PinnedSectionDropAreaProps> = ({
	isExpanded,
	hasFolders,
	onExpand,
	children,
}) => {
	const movedChat = movedChatOf(useDragOperation().source);
	const [isOpenedByDrag, setIsOpenedByDrag] = useState(false);
	const { ref } = useDroppable({
		id: "pinned-section",
		data: { pinnedSection: true } satisfies PinnedSectionData,
		disabled: !movedChat || !hasFolders || (isExpanded && !isOpenedByDrag),
		collisionDetector: pointerIntersection,
	});
	useDragDropMonitor({
		onDragOver: ({ operation }) => {
			if (!isExpanded && isPinnedSection(operation.target)) {
				setIsOpenedByDrag(true);
				onExpand();
			}
		},
		onDragEnd: () => setIsOpenedByDrag(false),
	});
	return <div ref={ref}>{children}</div>;
};
