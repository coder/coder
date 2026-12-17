import { API } from "#/api/api";
import { TarReader } from "#/utils/tar";
import { createTemplateVersionFileTree } from "#/utils/templateVersion";

export const uploadFile = () => {
	return {
		mutationFn: API.uploadFile,
	};
};

export const file = (fileId: string) => {
	return {
		queryKey: ["files", fileId],
		queryFn: () => API.getFile(fileId),
	};
};

/** Reads a tar file, with its file tree. */
export const fileArchive = (fileId: string) => {
	return {
		queryKey: ["files", fileId, "archive"],
		queryFn: async () => {
			const reader = new TarReader();
			await reader.readFile(await API.getFile(fileId));
			return { reader, fileTree: createTemplateVersionFileTree(reader) };
		},
	};
};
