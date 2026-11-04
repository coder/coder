import { useEffect, useState } from "react";
import { useQuery } from "react-query";
import { getErrorDetail } from "#/api/errors";
import { file } from "#/api/queries/files";
import { toast } from "#/components/Toaster/toast";
import type { FileTree } from "#/utils/filetree";
import { TarReader } from "#/utils/tar";
import { createTemplateVersionFileTree } from "#/utils/templateVersion";

/**
 * Downloads a tar archive of Terraform files and parses it into an editable
 * file tree. `tarFile` is the parsed archive, which `createArchiveFile` uses
 * to keep each entry's metadata, and `error` is a failed download or parse.
 */
export const useArchiveFileTree = (fileId: string | undefined) => {
	const fileQuery = useQuery({
		...file(fileId ?? ""),
		enabled: fileId !== undefined,
	});
	const [fileTree, setFileTree] = useState<FileTree | undefined>(undefined);
	const [tarFile, setTarFile] = useState<TarReader | undefined>(undefined);
	const [parseError, setParseError] = useState<unknown>();

	useEffect(() => {
		let stale = false;
		const initializeFileTree = async (file: ArrayBuffer) => {
			const tarFile = new TarReader();
			try {
				await tarFile.readFile(file);
				// Ignore stale updates if this effect has been cancelled.
				if (stale) {
					return;
				}
				setFileTree(createTemplateVersionFileTree(tarFile));
				setTarFile(tarFile);
			} catch (error) {
				console.error(error);
				if (!stale) {
					setParseError(error);
				}
				toast.error("Error on initializing the editor.", {
					description: getErrorDetail(error),
				});
			}
		};

		if (fileQuery.data) {
			void initializeFileTree(fileQuery.data);
		}

		return () => {
			stale = true;
		};
	}, [fileQuery.data]);

	return {
		fileTree,
		setFileTree,
		tarFile,
		error: fileQuery.error ?? parseError,
	};
};
