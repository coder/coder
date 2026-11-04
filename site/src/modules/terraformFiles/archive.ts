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
	// write() returns a Blob or an ArrayBuffer depending on the environment,
	// while the buffer it fills is always an ArrayBuffer.
	await tar.write();
	return new File([tar.buffer], fileName, { type: "application/x-tar" });
};
