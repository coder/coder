import { TriangleAlertIcon } from "lucide-react";
import { isBinaryData } from "#/modules/templates/TemplateFiles/isBinaryData";
import { type FileTree, getFileText, updateFile } from "#/utils/filetree";
import { MonacoEditor } from "./MonacoEditor";
import type { FileTreeChangeHandler } from "./types";

type TerraformFileEditorProps = {
	fileTree: FileTree;
	/** Omit to show the file read-only. */
	onFileTreeChange?: FileTreeChangeHandler;
	activePath: string | undefined;
};

/**
 * Edits, or shows read-only, the active file of the tree in Monaco, or
 * explains why it cannot.
 */
export const TerraformFileEditor: React.FC<TerraformFileEditorProps> = ({
	fileTree,
	onFileTreeChange,
	activePath,
}) => {
	if (!activePath) {
		return <div>No file opened</div>;
	}

	const editorValue = getFileText(activePath, fileTree);

	if (isBinaryData(editorValue)) {
		return (
			<div
				role="alert"
				className="w-full h-full flex items-center justify-center p-10"
			>
				<div className="flex flex-col items-center max-w-[420px] text-center">
					<TriangleAlertIcon className="text-content-warning size-icon-lg" />
					<p className="m-0 p-0 mt-6">
						The file is not displayed in the text editor because it is either
						binary or uses an unsupported text encoding.
					</p>
				</div>
			</div>
		);
	}

	return (
		<MonacoEditor
			value={editorValue}
			path={activePath}
			readOnly={!onFileTreeChange}
			onChange={
				onFileTreeChange &&
				((value) => {
					onFileTreeChange((fileTree) =>
						updateFile(activePath, value, fileTree),
					);
				})
			}
		/>
	);
};
