import set from "lodash/set";
import { isBinaryData } from "#/modules/templates/TemplateFiles/isBinaryData";
import { type FileTree, traverse } from "./filetree";
import { TarFileTypeCodes, TarReader, TarWriter } from "./tar";

// Content by filename
export type TemplateVersionFiles = Record<string, string>;

export const getTemplateVersionFiles = async (
	tarFile: ArrayBuffer,
): Promise<TemplateVersionFiles> => {
	const files: TemplateVersionFiles = {};
	const tarReader = new TarReader();
	await tarReader.readFile(tarFile);
	for (const file of tarReader.fileInfo) {
		if (file.type === TarFileTypeCodes.File) {
			const content = tarReader.getTextFile(file.name) as string;
			if (!isBinaryData(content)) {
				files[file.name] = tarReader.getTextFile(file.name) as string;
			}
		}
	}
	return files;
};

export const createTemplateVersionFileTree = (
	tarReader: TarReader,
): FileTree => {
	let fileTree: FileTree = {};
	for (const file of tarReader.fileInfo) {
		fileTree = set(
			fileTree,
			file.name.split("/").filter((part) => part !== ""),
			file.type === TarFileTypeCodes.Dir
				? {}
				: (tarReader.getTextFile(file.name) as string),
		);
	}
	return fileTree;
};

/**
 * Writes a file tree as a tar archive. An entry takes the file info of its
 * entry in `tarReader`, and an unchanged file its bytes. That entry is at the
 * path `movedFrom` gives for a moved file, else at the same path.
 */
export const generateVersionFiles = async (
	tarReader: TarReader | undefined,
	fileTree: FileTree,
	movedFrom: ReadonlyMap<string, string> = new Map(),
) => {
	const tar = new TarWriter();

	traverse(fileTree, (content, _filename, fullPath) => {
		// When a file is deleted. Don't add it to the tar.
		if (content === undefined) {
			return;
		}

		const basePath = movedFrom.get(fullPath) ?? fullPath;
		const baseFileInfo = tarReader?.fileInfo.find((i) => i.name === basePath);

		if (typeof content === "string") {
			// The text of a binary file does not hold its bytes.
			const data =
				tarReader?.getTextFile(basePath) === content
					? tarReader.getFileData(basePath)
					: undefined;
			tar.addFile(fullPath, data ?? content, baseFileInfo);
			return;
		}

		tar.addFolder(fullPath, baseFileInfo);
	});
	await tar.write();
	return new File([tar.buffer], "template.tar", { type: "application/x-tar" });
};
