import { type FileTree, traverse } from "#/utils/filetree";
import { type TarReader, TarWriter } from "#/utils/tar";

/**
 * Writes the file tree to a tar archive ready to upload. Entries that exist in
 * `baseArchive` keep its file modes, owners, and timestamps.
 */
export const createArchiveFile = async (
	fileTree: FileTree,
	baseArchive: TarReader | undefined,
	fileName: string,
): Promise<File> => {
	const tar = new TarWriter();

	traverse(fileTree, (content, _filename, fullPath) => {
		// When a file is deleted. Don't add it to the tar.
		if (content === undefined) {
			return;
		}

		const baseFileInfo = baseArchive?.fileInfo.find((i) => i.name === fullPath);

		if (typeof content === "string") {
			tar.addFile(fullPath, content, baseFileInfo);
			return;
		}

		tar.addFolder(fullPath, baseFileInfo);
	});
	const blob = (await tar.write()) as Blob;
	return new File([blob], fileName, { type: "application/x-tar" });
};
