import { PlusIcon } from "lucide-react";
import { useState } from "react";
import { Button } from "#/components/Button/Button";
import { Sidebar } from "#/components/FullPageLayout/Sidebar";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { TemplateFileTree } from "#/modules/templates/TemplateFiles/TemplateFileTree";
import {
	createFile,
	existsFile,
	type FileTree,
	isFolder,
	moveFile,
	removeFile,
} from "#/utils/filetree";
import {
	CreateFileDialog,
	DeleteFileDialog,
	RenameFileDialog,
} from "./FileDialog";
import type { FileTreeChangeHandler } from "./types";

type TerraformFilesSidebarProps = {
	fileTree: FileTree;
	/** Omit to list the files without actions that change them. */
	onFileTreeChange?: FileTreeChangeHandler;
	activePath: string | undefined;
	onActivePathChange: (path: string | undefined) => void;
};

/**
 * Lists the files being edited, with actions to create, rename, and delete
 * them when they can be changed.
 */
export const TerraformFilesSidebar: React.FC<TerraformFilesSidebarProps> = ({
	fileTree,
	onFileTreeChange,
	activePath,
	onActivePathChange,
}) => {
	const [createFileOpen, setCreateFileOpen] = useState(false);
	const [deleteFileOpen, setDeleteFileOpen] = useState<string>();
	const [renameFileOpen, setRenameFileOpen] = useState<string>();

	return (
		<Sidebar>
			<div className="h-[42px] py-0 pr-2 pl-4 flex items-center">
				<span className="text-content-primary text-sm">Files</span>

				{onFileTreeChange && (
					<>
						<div className="ml-auto [&_svg]:fill-content-primary">
							<Tooltip>
								<TooltipTrigger asChild>
									<Button
										size="icon"
										variant="subtle"
										aria-label="Create File"
										onClick={(event) => {
											setCreateFileOpen(true);
											event.currentTarget.blur();
										}}
									>
										<PlusIcon />
									</Button>
								</TooltipTrigger>
								<TooltipContent>Create File</TooltipContent>
							</Tooltip>
						</div>
						<CreateFileDialog
							fileTree={fileTree}
							open={createFileOpen}
							onClose={() => {
								setCreateFileOpen(false);
							}}
							checkExists={(path) => existsFile(path, fileTree)}
							onConfirm={(path) => {
								onFileTreeChange((fileTree) => createFile(path, fileTree, ""));
								onActivePathChange(path);
								setCreateFileOpen(false);
							}}
						/>
						<DeleteFileDialog
							onConfirm={() => {
								if (!deleteFileOpen) {
									throw new Error("delete file must be set");
								}
								onFileTreeChange((fileTree) =>
									removeFile(deleteFileOpen, fileTree),
								);
								setDeleteFileOpen(undefined);
								if (activePath === deleteFileOpen) {
									onActivePathChange(undefined);
								}
							}}
							open={Boolean(deleteFileOpen)}
							onClose={() => setDeleteFileOpen(undefined)}
							filename={deleteFileOpen || ""}
						/>
						<RenameFileDialog
							fileTree={fileTree}
							open={Boolean(renameFileOpen)}
							onClose={() => {
								setRenameFileOpen(undefined);
							}}
							filename={renameFileOpen || ""}
							checkExists={(path) => existsFile(path, fileTree)}
							onConfirm={(newPath) => {
								if (!renameFileOpen) {
									return;
								}
								onFileTreeChange((fileTree) =>
									moveFile(renameFileOpen, newPath, fileTree),
								);
								onActivePathChange(newPath);
								setRenameFileOpen(undefined);
							}}
						/>
					</>
				)}
			</div>
			<TemplateFileTree
				fileTree={fileTree}
				onDelete={onFileTreeChange && setDeleteFileOpen}
				onSelect={(filePath) => {
					if (!isFolder(filePath, fileTree)) {
						onActivePathChange(filePath);
					}
				}}
				onRename={onFileTreeChange && setRenameFileOpen}
				activePath={activePath}
			/>
		</Sidebar>
	);
};
