import type { FileDiffMetadata } from "@pierre/diffs";
import type { CodeViewHandle } from "@pierre/diffs/react";
import type { FetchQueryOptions, QueryClient } from "react-query";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import type { ChatDiffFileContents } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { restoreDiffFiles } from "./restoreDiffFiles";

/** Builds the query for the new side of a file in the current patch. */
export type GetFileQuery = (
	path: string,
	newObjectId: string | undefined,
) => FetchQueryOptions<ChatDiffFileContents> | undefined;

// File APIs follow symlinks or refuse non-regular files. Use the link target
// or submodule commit recorded in the patch instead.
const patchOnlyModes = new Set(["120000", "160000"]);

/** Loads the files needed for one CodeView expansion. */
export async function loadDiffFile(
	file: FileDiffMetadata,
	queryClient: QueryClient,
	getFileQuery: GetFileQuery,
	getItem: CodeViewHandle<string, undefined>["getItem"],
) {
	const keepCollapsed = (error: unknown) => {
		const message = getErrorMessage(error, "Failed to load the file.");
		const current = getItem(file.name);
		if (current?.type === "diff" && current.fileDiff === file) {
			toast.error(message, { description: getErrorDetail(error) });
		}
		// CodeView hydrates every fulfilled load and has no skip result.
		return Promise.reject(error instanceof Error ? error : new Error(message));
	};

	let contents: string;
	if (patchOnlyModes.has(file.mode ?? "")) {
		contents = file.additionLines.join("");
	} else {
		const query = getFileQuery(file.name, file.newObjectId);
		if (!query) {
			return keepCollapsed({
				message: "Cannot verify this file against the diff.",
				detail: "Refresh to load the latest changes.",
			});
		}
		try {
			({ contents } = await queryClient.fetchQuery({
				...query,
				gcTime: 0,
				retry: false,
			}));
		} catch (error) {
			return keepCollapsed(error);
		}
	}

	const files = restoreDiffFiles(file, contents);
	if (!files) {
		return keepCollapsed({
			message: "The file does not match this diff.",
			detail:
				"The diff could not be applied to the file contents. Refresh to load the latest changes.",
		});
	}
	return files;
}
