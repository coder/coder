import { ArrowDownIcon, ArrowUpIcon, SquarePenIcon } from "lucide-react";
import { Link, type To } from "react-router";
import type { ChatProjectPermissions } from "#/api/typesGenerated";
import type {
	ContextMenuItem,
	ContextMenuSeparator,
} from "#/components/ContextMenu/ContextMenu";
import type {
	DropdownMenuItem,
	DropdownMenuSeparator,
} from "#/components/DropdownMenu/DropdownMenu";
import { highlightComposerState } from "../../../utils/composerHighlight";

type ProjectActionsMenuItem = typeof DropdownMenuItem | typeof ContextMenuItem;
type ProjectActionsMenuSeparator =
	| typeof DropdownMenuSeparator
	| typeof ContextMenuSeparator;

type ProjectActionsMenuItemsProps = {
	readonly Item: ProjectActionsMenuItem;
	readonly Separator: ProjectActionsMenuSeparator;
	/** Adds a "New chat" item linking here. Omit on the project page itself. */
	readonly projectPath?: To;
	readonly onNewChatInPlace?: () => void;
	readonly onPin?: () => void;
	readonly onUnpin?: () => void;
	readonly onMoveUp?: () => void;
	readonly onMoveDown?: () => void;
	readonly permissions: ChatProjectPermissions;
	readonly onEdit: () => void;
	readonly onDelete: () => void;
};

/** Reports whether ProjectActionsMenuItems renders any permission-gated item. */
export const hasProjectUpdateOrDeleteAction = (
	permissions: ChatProjectPermissions,
) => permissions.update || permissions.delete;

/** Project actions shared by dropdown and context menus. */
export const ProjectActionsMenuItems: React.FC<
	ProjectActionsMenuItemsProps
> = ({
	Item,
	Separator,
	projectPath,
	onNewChatInPlace,
	onPin,
	onUnpin,
	onMoveUp,
	onMoveDown,
	permissions,
	onEdit,
	onDelete,
}) => {
	const hasItemsAboveDelete = onPin || onUnpin || permissions.update;
	return (
		<>
			{projectPath !== undefined && (
				<>
					<Item asChild>
						<Link
							to={projectPath}
							state={onNewChatInPlace ? highlightComposerState : undefined}
							onClick={onNewChatInPlace}
						>
							<SquarePenIcon />
							New chat
						</Link>
					</Item>
					{(onPin ||
						onUnpin ||
						hasProjectUpdateOrDeleteAction(permissions)) && <Separator />}
				</>
			)}
			{onPin && <Item onSelect={onPin}>Pin</Item>}
			{onUnpin && <Item onSelect={onUnpin}>Unpin</Item>}
			{onMoveUp && (
				<Item onSelect={onMoveUp}>
					<ArrowUpIcon />
					Move up
				</Item>
			)}
			{onMoveDown && (
				<Item onSelect={onMoveDown}>
					<ArrowDownIcon />
					Move down
				</Item>
			)}
			{permissions.update && <Item onSelect={onEdit}>Edit</Item>}
			{permissions.delete && (
				<>
					{hasItemsAboveDelete && <Separator />}
					<Item
						className="text-content-destructive focus:text-content-destructive"
						onSelect={onDelete}
					>
						Delete
					</Item>
				</>
			)}
		</>
	);
};
