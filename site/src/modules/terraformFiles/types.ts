import type { FileTree } from "#/utils/filetree";

/**
 * Receives an updater that maps the current file tree to the next one, so
 * each edit applies to the latest tree.
 */
export type FileTreeChangeHandler = (
	updater: (fileTree: FileTree) => FileTree,
) => void;
