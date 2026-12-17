import { PlusIcon, TriangleAlertIcon } from "lucide-react";
import { useState } from "react";
import { Button } from "#/components/Button/Button";
import { Sidebar } from "#/components/FullPageLayout/Sidebar";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { MonacoEditor } from "#/modules/templates/MonacoEditor/MonacoEditor";
import { isBinaryData } from "#/modules/templates/TemplateFiles/isBinaryData";
import { TemplateFileTree } from "#/modules/templates/TemplateFiles/TemplateFileTree";
import {
	createFile,
	existsFile,
	type FileTree,
	getFileText,
	isFolder,
	moveFile,
	removeFile,
	updateFile,
} from "#/utils/filetree";
import {
	CreateFileDialog,
	DeleteFileDialog,
	RenameFileDialog,
} from "./FileDialog";

type FileTreeEditorProps = {
	fileTree: FileTree;
	/** Receives each create, rename, delete and edit of a file. */
	onFileTreeChange: (updater: (fileTree: FileTree) => FileTree) => void;
	/** Receives the old and new path of each renamed file. */
	onMoveFile?: (from: string, to: string) => void;
	activePath: string | undefined;
	onActivePathChange: (path: string | undefined) => void;
	/** Shown under the editor. */
	footer?: React.ReactNode;
};

/**
 * A file tree, with the dialogs that create, rename and delete files, beside
 * an editor of the open file. Rendered as two children of a flex row.
 */
export const FileTreeEditor: React.FC<FileTreeEditorProps> = ({
	fileTree,
	onFileTreeChange,
	onMoveFile,
	activePath,
	onActivePathChange,
	footer,
}) => {
	const [isCreatingFile, setIsCreatingFile] = useState(false);
	const [fileToDelete, setFileToDelete] = useState<string>();
	const [fileToRename, setFileToRename] = useState<string>();
	const editorValue = activePath ? getFileText(activePath, fileTree) : "";

	return (
		<>
			<Sidebar>
				<div className="h-10.5 py-0 pr-2 pl-4 flex items-center">
					<span className="text-content-primary text-sm">Files</span>

					<div className="ml-auto [&_svg]:fill-content-primary">
						<Tooltip>
							<TooltipTrigger asChild>
								<Button
									size="icon"
									variant="subtle"
									aria-label="Create file"
									onClick={(event) => {
										setIsCreatingFile(true);
										event.currentTarget.blur();
									}}
								>
									<PlusIcon />
								</Button>
							</TooltipTrigger>
							<TooltipContent>Create file</TooltipContent>
						</Tooltip>
					</div>
					<CreateFileDialog
						fileTree={fileTree}
						open={isCreatingFile}
						onClose={() => {
							setIsCreatingFile(false);
						}}
						checkExists={(path) => existsFile(path, fileTree)}
						onConfirm={(path) => {
							onFileTreeChange((fileTree) => createFile(path, fileTree, ""));
							onActivePathChange(path);
							setIsCreatingFile(false);
						}}
					/>
					<DeleteFileDialog
						onConfirm={() => {
							if (!fileToDelete) {
								throw new Error("delete file must be set");
							}
							onFileTreeChange((fileTree) =>
								removeFile(fileToDelete, fileTree),
							);
							setFileToDelete(undefined);
							if (activePath === fileToDelete) {
								onActivePathChange(undefined);
							}
						}}
						open={Boolean(fileToDelete)}
						onClose={() => setFileToDelete(undefined)}
						filename={fileToDelete || ""}
					/>
					<RenameFileDialog
						fileTree={fileTree}
						open={Boolean(fileToRename)}
						onClose={() => {
							setFileToRename(undefined);
						}}
						filename={fileToRename || ""}
						checkExists={(path) => existsFile(path, fileTree)}
						onConfirm={(newPath) => {
							if (!fileToRename) {
								return;
							}
							onFileTreeChange((fileTree) =>
								moveFile(fileToRename, newPath, fileTree),
							);
							onMoveFile?.(fileToRename, newPath);
							onActivePathChange(newPath);
							setFileToRename(undefined);
						}}
					/>
				</div>
				<TemplateFileTree
					fileTree={fileTree}
					onDelete={(file) => setFileToDelete(file)}
					onSelect={(filePath) => {
						if (!isFolder(filePath, fileTree)) {
							onActivePathChange(filePath);
						}
					}}
					onRename={(file) => setFileToRename(file)}
					activePath={activePath}
				/>
			</Sidebar>

			<div className="flex flex-col w-full min-h-full overflow-hidden">
				<div className="flex-1 overflow-y-auto" data-pixel="ignore">
					{activePath ? (
						isBinaryData(editorValue) ? (
							<div
								role="alert"
								className="size-full flex items-center justify-center p-10"
							>
								<div className="flex flex-col items-center max-w-105 text-center">
									<TriangleAlertIcon className="text-border-warning size-icon-lg" />
									<p className="m-0 p-0 mt-6">
										The file is not displayed in the text editor because it is
										either binary or uses an unsupported text encoding.
									</p>
								</div>
							</div>
						) : (
							<MonacoEditor
								value={editorValue}
								path={activePath}
								onChange={(value) => {
									onFileTreeChange((fileTree) =>
										updateFile(activePath, value, fileTree),
									);
								}}
							/>
						)
					) : (
						<div>No file opened</div>
					)}
				</div>

				{footer}
			</div>
		</>
	);
};
