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
) => FetchQueryOptions<ChatDiffFileContents>;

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
	try {
		if (file.mode && patchOnlyModes.has(file.mode)) {
			return restoreDiffFiles(file, file.additionLines.join(""));
		}
		const { contents } = await queryClient.fetchQuery({
			...getFileQuery(file.name, file.newObjectId),
			gcTime: 0,
			retry: false,
		});
		return restoreDiffFiles(file, contents);
	} catch (error) {
		const current = getItem(file.name);
		if (current?.type === "diff" && current.fileDiff === file) {
			toast.error(getErrorMessage(error, "Failed to load the file."), {
				description: getErrorDetail(error),
			});
		}
		throw error;
	}
}
