import type { FileDiffMetadata } from "@pierre/diffs";
import type { CodeViewHandle } from "@pierre/diffs/react";
import { type FetchQueryOptions, useQueryClient } from "react-query";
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

/** Provides the file loader invoked by CodeView's expand interaction. */
export function useDiffFileLoader(
	getFileQuery: GetFileQuery | undefined,
	view: React.RefObject<CodeViewHandle<string, undefined> | null>,
) {
	const queryClient = useQueryClient();
	if (!getFileQuery) return undefined;

	return async (file: FileDiffMetadata) => {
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
			const current = view.current?.getItem(file.name);
			if (current?.type === "diff" && current.fileDiff === file) {
				toast.error(getErrorMessage(error, "Failed to load the file."), {
					description: getErrorDetail(error),
				});
			}
			throw error;
		}
	};
}
