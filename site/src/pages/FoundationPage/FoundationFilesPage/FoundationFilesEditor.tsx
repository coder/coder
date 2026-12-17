import { useState } from "react";
import { Link } from "react-router";
import type { FoundationVersionPushRequest } from "#/api/queries/foundations";
import { Alert } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { FileTreeEditor } from "#/modules/templates/FileTreeEditor/FileTreeEditor";
import { type FileTree, findEntrypointFile } from "#/utils/filetree";
import { SaveFoundationVersionDialog } from "./SaveFoundationVersionDialog";

type FoundationFilesEditorProps = {
	/** Seeds the editor when it mounts. */
	initialFileTree: FileTree;
	/**
	 * The foundation's latest version. A change after the editor mounts shows
	 * a notice.
	 */
	latestVersionId: string | undefined;
	/** The version picker, absent while the foundation has no version. */
	versionSelect: React.ReactNode;
	/** Set once the files are edited in this editor. */
	isDirty: boolean;
	isFirstVersion: boolean;
	onEdit: () => void;
	cancelLink: string;
	isSaving: boolean;
	saveError: unknown;
	/** Gets the files, and the base path of each moved file by its path. */
	onSave: (
		files: FileTree,
		movedFrom: ReadonlyMap<string, string>,
		request: FoundationVersionPushRequest,
	) => void;
	onCloseSaveDialog: () => void;
};

/** Edits a foundation version's files and saves them as a new version. */
export const FoundationFilesEditor: React.FC<FoundationFilesEditorProps> = ({
	initialFileTree,
	latestVersionId,
	versionSelect,
	isDirty,
	isFirstVersion,
	onEdit,
	cancelLink,
	isSaving,
	saveError,
	onSave,
	onCloseSaveDialog,
}) => {
	const [fileTree, setFileTree] = useState(initialFileTree);
	const [movedFrom, setMovedFrom] = useState<ReadonlyMap<string, string>>(
		() => new Map(),
	);
	const [activePath, setActivePath] = useState(() =>
		findEntrypointFile(initialFileTree),
	);
	const [isSaveDialogOpen, setIsSaveDialogOpen] = useState(false);
	const [openedLatestVersionId] = useState(latestVersionId);

	return (
		<div className="flex flex-col gap-6">
			{latestVersionId !== openedLatestVersionId && !isSaving && (
				<Alert severity="info">
					A new version was pushed after this editor opened.
				</Alert>
			)}
			<div className="flex items-center gap-2">
				{versionSelect}
				<div className="ml-auto flex gap-2">
					<Button variant="outline" asChild>
						<Link to={cancelLink}>Cancel</Link>
					</Button>
					<Button
						disabled={!isFirstVersion && !isDirty}
						onClick={() => setIsSaveDialogOpen(true)}
					>
						Save version
					</Button>
				</div>
			</div>

			<div className="flex h-160 overflow-hidden rounded-lg border">
				<FileTreeEditor
					fileTree={fileTree}
					onFileTreeChange={(updater) => {
						setFileTree(updater);
						onEdit();
					}}
					onMoveFile={(from, to) =>
						setMovedFrom((current) => {
							const next = new Map(current);
							next.delete(from);
							next.set(to, current.get(from) ?? from);
							return next;
						})
					}
					activePath={activePath}
					onActivePathChange={setActivePath}
				/>
			</div>

			<SaveFoundationVersionDialog
				open={isSaveDialogOpen}
				isSaving={isSaving}
				error={saveError}
				onClose={() => {
					setIsSaveDialogOpen(false);
					onCloseSaveDialog();
				}}
				onSave={(request) => onSave(fileTree, movedFrom, request)}
			/>
		</div>
	);
};
