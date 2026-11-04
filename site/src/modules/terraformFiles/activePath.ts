import { existsFile, type FileTree, traverse } from "#/utils/filetree";

const defaultMainTerraformFile = "main.tf";
const activePathSearchParam = "path";

// findEntrypointFile function locates the entrypoint file to open in the Editor.
// It browses the filetree following these steps:
// 1. If "main.tf" exists in root, return it.
// 2. Traverse through sub-directories.
// 3. If "main.tf" exists in a sub-directory, skip further browsing, and return the path.
// 4. If "main.tf" was not found, return the last reviewed "".tf" file.
export const findEntrypointFile = (fileTree: FileTree): string | undefined => {
	let initialFile: string | undefined;

	if (Object.keys(fileTree).find((key) => key === defaultMainTerraformFile)) {
		return defaultMainTerraformFile;
	}

	let skip = false;
	traverse(fileTree, (_, filename, path) => {
		if (skip) {
			return;
		}

		if (filename === defaultMainTerraformFile) {
			initialFile = path;
			skip = true;
			return;
		}

		if (filename.endsWith(".tf")) {
			initialFile = path;
		}
	});

	return initialFile;
};

/**
 * Returns a copy of the search parameters that names the active file in
 * `path`, or clears it.
 */
export const setActivePath = (
	searchParams: URLSearchParams,
	path: string | undefined,
): URLSearchParams => {
	const next = new URLSearchParams(searchParams);
	if (path) {
		next.set(activePathSearchParam, path);
	} else {
		next.delete(activePathSearchParam);
	}
	return next;
};

/**
 * Returns the file named by the `path` search parameter when it exists in the
 * tree, else the entrypoint file.
 */
export const getActivePath = (
	searchParams: URLSearchParams,
	fileTree: FileTree,
): string | undefined => {
	const selectedPath = searchParams.get(activePathSearchParam);
	if (selectedPath && existsFile(selectedPath, fileTree)) {
		return selectedPath;
	}
	return findEntrypointFile(fileTree);
};
