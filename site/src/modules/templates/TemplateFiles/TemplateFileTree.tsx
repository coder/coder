import { cn } from "cn";
import {
	EllipsisIcon,
	FolderIcon,
	FolderOpenIcon,
	PencilIcon,
	Trash2Icon,
} from "lucide-react";
import { useState } from "react";
import { Button } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import type { FileTree } from "#/utils/filetree";
import { getTemplateFileIcon } from "./TemplateFileIcon";

const isFolder = (content?: FileTree | string): content is FileTree =>
	typeof content === "object";

type FileTreeEntry = [key: string, content: FileTree | string];
function compareFileTreeEntries(
	[keyA, contentA]: FileTreeEntry,
	[keyB, contentB]: FileTreeEntry,
) {
	// A and B are either both files or both folders, so they should be sorted
	// lexically.
	if (isFolder(contentA) === isFolder(contentB)) {
		return keyA.localeCompare(keyB);
	}
	// Either A or B is a folder, and the other is a file. Put whichever one is a
	// folder first.
	return isFolder(contentA) ? -1 : 1;
}

type TemplateFilesTreeProps = {
	onDelete?: (path: string) => void;
	onRename?: (path: string) => void;
	fileTree: FileTree;
	activePath?: string;
	Label?: React.FC<{
		path: string;
		filename: string;
		label: string;
		isFolder: boolean;
	}>;
} & (
	| { getFileHref: (path: string) => string; onSelect?: never }
	| { getFileHref?: never; onSelect: (path: string) => void }
);

export const TemplateFileTree: React.FC<TemplateFilesTreeProps> = ({
	fileTree,
	getFileHref,
	activePath,
	onDelete,
	onRename,
	onSelect,
	Label,
}) => {
	const buildTreeItems = (
		label: string,
		filename: string,
		content?: FileTree | string,
		parentPath?: string,
		depth = 0,
	): React.JSX.Element => {
		const currentPath = parentPath ? `${parentPath}/${filename}` : filename;
		// Used to group empty folders in one single label like VSCode does.
		const shouldGroupFolder =
			isFolder(content) &&
			Object.keys(content).length === 1 &&
			isFolder(Object.values(content)[0]);
		const isHiddenFile = currentPath.startsWith(".");

		if (shouldGroupFolder) {
			const firstChildFileName = Object.keys(content)[0];
			const child = content[firstChildFileName];
			return buildTreeItems(
				`${label} / ${firstChildFileName}`,
				firstChildFileName,
				child,
				currentPath,
				depth,
			);
		}

		const labelContent = Label ? (
			<Label
				path={currentPath}
				label={label}
				filename={filename}
				isFolder={isFolder(content)}
			/>
		) : (
			label
		);

		const nodeProps = {
			label: labelContent,
			isHidden: isHiddenFile,
			isActive: currentPath === activePath,
			depth,
			onDelete: onDelete && (() => onDelete(currentPath)),
			onRename: onRename && (() => onRename(currentPath)),
		};

		if (isFolder(content)) {
			return (
				<FolderNode
					key={currentPath}
					{...nodeProps}
					onClick={onSelect && (() => onSelect(currentPath))}
				>
					{Object.entries(content)
						.sort(compareFileTreeEntries)
						.map(([filename, child]) =>
							buildTreeItems(filename, filename, child, currentPath, depth + 1),
						)}
				</FolderNode>
			);
		}

		const Icon = getTemplateFileIcon(filename);
		const interaction = getFileHref
			? { href: getFileHref(currentPath) }
			: { onClick: () => onSelect(currentPath) };

		return (
			<FileNode
				key={currentPath}
				icon={
					<Icon aria-hidden="true" className="size-3 shrink-0 text-current" />
				}
				{...nodeProps}
				{...interaction}
			/>
		);
	};

	return (
		<div>
			{Object.entries(fileTree)
				.sort(compareFileTreeEntries)
				.map(([filename, child]) => buildTreeItems(filename, filename, child))}
		</div>
	);
};

type TreeNodeProps = {
	label: React.ReactNode;
	icon: React.ReactNode;
	isHidden: boolean;
	isActive: boolean;
	depth: number;
	onDelete?: () => void;
	onRename?: () => void;
};

const nodeClasses =
	"grow flex h-8 cursor-pointer select-none items-center gap-2 " +
	"border-none bg-transparent px-4 text-sm text-left " +
	"focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link focus-visible:ring-inset";

type FileNodeProps = TreeNodeProps &
	({ href: string; onClick?: never } | { href?: never; onClick: () => void });

const FileNode: React.FC<FileNodeProps> = ({
	href,
	label,
	icon,
	isHidden,
	isActive,
	depth,
	onClick,
	onDelete,
	onRename,
}) => {
	const className = cn(
		nodeClasses,
		isHidden ? "text-content-secondary" : "text-content-primary",
		isActive && "text-content-link",
	);
	const style = { paddingLeft: `${(depth + 1) * 8 + 8}px` };
	const content = (
		<>
			{icon}
			<span className="truncate">{label}</span>
		</>
	);

	return (
		<div
			className={cn(
				"group/tree-item flex flex-row items-center justify-between",
				"hover:bg-surface-secondary",
				isActive && "bg-surface-sky",
			)}
		>
			{href !== undefined ? (
				<a href={href} className={cn(className, "no-underline")} style={style}>
					{content}
				</a>
			) : (
				<button
					type="button"
					onClick={onClick}
					className={className}
					style={style}
				>
					{content}
				</button>
			)}
			<MoreMenu onRename={onRename} onDelete={onDelete} />
		</div>
	);
};

type FolderNodeProps = Omit<TreeNodeProps, "icon"> & {
	onClick?: () => void;
	children: React.ReactNode;
};

const FolderNode: React.FC<FolderNodeProps> = ({
	label,
	isHidden,
	isActive,
	depth,
	onClick,
	onDelete,
	onRename,
	children,
}) => {
	const [open, setOpen] = useState(true);

	return (
		<Collapsible open={open} onOpenChange={setOpen}>
			<div
				className={cn(
					"group/tree-item flex flex-row items-center justify-between",
					"hover:bg-surface-secondary",
					isActive && "bg-surface-sky",
				)}
			>
				<CollapsibleTrigger asChild>
					<button
						type="button"
						className={cn(
							nodeClasses,
							isHidden ? "text-content-secondary" : "text-content-primary",
							isActive && "text-content-link",
						)}
						aria-expanded={open}
						style={{ paddingLeft: `${(depth + 1) * 8 + 8}px` }}
						onClick={onClick}
					>
						{open ? (
							<FolderOpenIcon className="size-3 shrink-0 text-current" />
						) : (
							<FolderIcon className="size-3 shrink-0 text-current" />
						)}
						<span className="truncate">{label}</span>
					</button>
				</CollapsibleTrigger>
				<MoreMenu onRename={onRename} onDelete={onDelete} />
			</div>
			<CollapsibleContent>{children}</CollapsibleContent>
		</Collapsible>
	);
};

type MoreMenuProps = {
	onRename?: () => void;
	onDelete?: () => void;
};

const MoreMenu: React.FC<MoreMenuProps> = ({ onRename, onDelete }) => {
	if (!onRename && !onDelete) {
		return null;
	}

	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<Button
					size="icon"
					variant="subtle"
					className={cn(
						"size-6 shrink-0",
						"opacity-0 transition-opacity",
						"group-hover/tree-item:opacity-100",
						"focus-visible:opacity-100",
						"data-[state=open]:opacity-100",
					)}
					onClick={(e) => e.stopPropagation()}
				>
					<EllipsisIcon className="size-4" />
					<span className="sr-only">File actions</span>
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent align="end">
				{onRename && (
					<DropdownMenuItem onClick={onRename}>
						<PencilIcon />
						Rename
					</DropdownMenuItem>
				)}
				{onDelete && (
					<DropdownMenuItem
						className="text-content-destructive focus:text-content-destructive"
						onClick={onDelete}
					>
						<Trash2Icon />
						Delete&hellip;
					</DropdownMenuItem>
				)}
			</DropdownMenuContent>
		</DropdownMenu>
	);
};
