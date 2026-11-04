import { useEffect, useEffectEvent, useRef } from "react";
import { Link as RouterLink } from "react-router";
import type { Foundation, FoundationVersion } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { Link } from "#/components/Link/Link";
import { Loader } from "#/components/Loader/Loader";
import { BuildActionButton } from "#/modules/foundations/BuildActionButton";
import { getApplyBlockedReason } from "#/modules/foundations/builds";
import { FoundationVersionLabel } from "#/modules/foundations/FoundationVersionLabel";
import { TerraformFileEditor } from "#/modules/terraformFiles/TerraformFileEditor";
import { TerraformFilesSidebar } from "#/modules/terraformFiles/TerraformFilesSidebar";
import type { FileTreeChangeHandler } from "#/modules/terraformFiles/types";
import type { FileTree } from "#/utils/filetree";
import { SaveFoundationVersionDialog } from "./SaveFoundationVersionDialog";

type FoundationFilesPageViewProps = {
	foundation: Foundation;
	/** The version whose files are shown. Undefined before the first one. */
	version: FoundationVersion | undefined;
	versionsPath: string;
	/** Undefined while the version's files load. */
	fileTree: FileTree | undefined;
	filesError: unknown;
	onFileTreeChange: FileTreeChangeHandler;
	activePath: string | undefined;
	onActivePathChange: (path: string | undefined) => void;
	hasUnsavedChanges: boolean;
	/**
	 * Moves focus to Save, then calls `onSaveButtonFocused`. A save replaces
	 * the editor, and with it the Save button that focus would return to when
	 * the dialog closes.
	 */
	focusSaveButton: boolean;
	onSaveButtonFocused: () => void;
	/** Whether the user may change the files and save them as a version. */
	canEdit: boolean;
	canPlan: boolean;
	canApply: boolean;
	isSaveDialogOpen: boolean;
	onSaveDialogOpenChange: (open: boolean) => void;
	isSaving: boolean;
	saveError: unknown;
	onSave: (message: string) => void;
	isPlanning: boolean;
	onPlan: () => void;
	onApply: () => void;
};

/**
 * Edits a foundation version's Terraform files. Saving creates a new version
 * without touching infrastructure, and Plan and Apply act on the version shown
 * once its changes are saved.
 */
export const FoundationFilesPageView: React.FC<
	FoundationFilesPageViewProps
> = ({
	foundation,
	version,
	versionsPath,
	fileTree,
	filesError,
	onFileTreeChange,
	activePath,
	onActivePathChange,
	hasUnsavedChanges,
	focusSaveButton,
	onSaveButtonFocused,
	canEdit,
	canPlan,
	canApply,
	isSaveDialogOpen,
	onSaveDialogOpenChange,
	isSaving,
	saveError,
	onSave,
	isPlanning,
	onPlan,
	onApply,
}) => {
	if (!version && !canEdit) {
		return (
			<EmptyState
				message="No files yet"
				description="This foundation has no versions. Someone who can edit it can create the first one."
			/>
		);
	}

	return (
		<div className="flex flex-col gap-4">
			<div className="flex flex-wrap items-center justify-between gap-4">
				<VersionSummary
					foundation={foundation}
					version={version}
					versionsPath={versionsPath}
					canEdit={canEdit}
				/>
				<FilesActions
					foundation={foundation}
					version={version}
					hasUnsavedChanges={hasUnsavedChanges}
					focusSaveButton={focusSaveButton}
					onSaveButtonFocused={onSaveButtonFocused}
					canEdit={canEdit}
					canPlan={canPlan}
					canApply={canApply}
					isSaving={isSaving}
					onOpenSaveDialog={() => onSaveDialogOpenChange(true)}
					isPlanning={isPlanning}
					onPlan={onPlan}
					onApply={onApply}
				/>
			</div>

			{Boolean(saveError) && <ErrorAlert error={saveError} />}

			{!fileTree && filesError ? (
				<ErrorAlert error={filesError} />
			) : (
				<div className="flex h-[70vh] min-h-96 overflow-hidden rounded-lg border border-solid border-border">
					{fileTree ? (
						<FilesPane
							fileTree={fileTree}
							onFileTreeChange={canEdit ? onFileTreeChange : undefined}
							activePath={activePath}
							onActivePathChange={onActivePathChange}
						/>
					) : (
						<Loader />
					)}
				</div>
			)}

			<SaveFoundationVersionDialog
				open={isSaveDialogOpen}
				isSaving={isSaving}
				onClose={() => onSaveDialogOpenChange(false)}
				onConfirm={onSave}
			/>
		</div>
	);
};

type VersionSummaryProps = {
	foundation: Foundation;
	version: FoundationVersion | undefined;
	versionsPath: string;
	canEdit: boolean;
};

const VersionSummary: React.FC<VersionSummaryProps> = ({
	foundation,
	version,
	versionsPath,
	canEdit,
}) => {
	if (!version) {
		return (
			<span className="text-sm text-content-secondary">
				No versions yet. Create files, then save the first version.
			</span>
		);
	}

	return (
		<div className="flex flex-wrap items-center gap-2 text-sm">
			<span className="text-content-secondary">Version</span>
			<FoundationVersionLabel foundation={foundation} version={version} />
			{!canEdit && <Badge size="sm">Read-only</Badge>}
			<Link asChild showExternalIcon={false}>
				<RouterLink to={versionsPath}>All versions</RouterLink>
			</Link>
		</div>
	);
};

type FilesActionsProps = {
	foundation: Foundation;
	version: FoundationVersion | undefined;
	hasUnsavedChanges: boolean;
	focusSaveButton: boolean;
	onSaveButtonFocused: () => void;
	canEdit: boolean;
	canPlan: boolean;
	canApply: boolean;
	isSaving: boolean;
	onOpenSaveDialog: () => void;
	isPlanning: boolean;
	onPlan: () => void;
	onApply: () => void;
};

const FilesActions: React.FC<FilesActionsProps> = ({
	foundation,
	version,
	hasUnsavedChanges,
	focusSaveButton,
	onSaveButtonFocused,
	canEdit,
	canPlan,
	canApply,
	isSaving,
	onOpenSaveDialog,
	isPlanning,
	onPlan,
	onApply,
}) => {
	const saveButtonRef = useRef<HTMLButtonElement>(null);
	const onFocused = useEffectEvent(onSaveButtonFocused);
	// Not autoFocus, which only applies on mount: on a foundation's first save,
	// the saved version's editor can mount before the save settles.
	useEffect(() => {
		if (focusSaveButton) {
			saveButtonRef.current?.focus();
			onFocused();
		}
	}, [focusSaveButton]);

	const getBuildBlockedReason = (verb: string): string | undefined => {
		if (!version) {
			return `Save a version before you ${verb}.`;
		}
		if (hasUnsavedChanges) {
			return `Save your changes before you ${verb}.`;
		}
		return undefined;
	};

	return (
		<div className="flex flex-wrap items-center gap-2">
			{hasUnsavedChanges && (
				<span className="text-sm text-content-secondary">Unsaved changes</span>
			)}
			{canEdit && (
				<BuildActionButton
					ref={saveButtonRef}
					disabledReason={
						hasUnsavedChanges ? undefined : "There are no changes to save."
					}
					isLoading={isSaving}
					onClick={onOpenSaveDialog}
				>
					Save&hellip;
				</BuildActionButton>
			)}
			{canPlan && (
				<BuildActionButton
					variant="outline"
					disabledReason={getBuildBlockedReason("plan")}
					isLoading={isPlanning}
					onClick={onPlan}
				>
					Plan this version
				</BuildActionButton>
			)}
			{canApply && (
				<BuildActionButton
					variant="outline"
					disabledReason={
						getBuildBlockedReason("apply") ?? getApplyBlockedReason(foundation)
					}
					onClick={onApply}
				>
					Apply this version&hellip;
				</BuildActionButton>
			)}
		</div>
	);
};

type FilesPaneProps = {
	fileTree: FileTree;
	/** Omit to show the files read-only. */
	onFileTreeChange?: FileTreeChangeHandler;
	activePath: string | undefined;
	onActivePathChange: (path: string | undefined) => void;
};

const FilesPane: React.FC<FilesPaneProps> = ({
	fileTree,
	onFileTreeChange,
	activePath,
	onActivePathChange,
}) => {
	return (
		<>
			<TerraformFilesSidebar
				fileTree={fileTree}
				onFileTreeChange={onFileTreeChange}
				activePath={activePath}
				onActivePathChange={onActivePathChange}
			/>
			{activePath ? (
				<div className="min-w-0 flex-1 overflow-y-auto" data-pixel="ignore">
					<TerraformFileEditor
						fileTree={fileTree}
						onFileTreeChange={onFileTreeChange}
						activePath={activePath}
					/>
				</div>
			) : (
				<EmptyState
					className="flex-1"
					message="No file open"
					description={
						onFileTreeChange
							? "Create a file, or select one from the list."
							: "Select a file from the list."
					}
				/>
			)}
		</>
	);
};

type FoundationVersionNotFoundProps = {
	/** Undefined when the latest version is missing. */
	versionName: string | undefined;
	versionsPath: string;
};

/**
 * Explains that the version the URL names, or the latest version when it names
 * none, does not exist.
 */
export const FoundationVersionNotFound: React.FC<
	FoundationVersionNotFoundProps
> = ({ versionName, versionsPath }) => {
	return (
		<EmptyState
			message={
				versionName
					? `Version ${versionName} not found`
					: "Latest version not found"
			}
			description="This foundation has no such version."
			cta={
				<Button asChild variant="outline">
					<RouterLink to={versionsPath}>All versions</RouterLink>
				</Button>
			}
		/>
	);
};
