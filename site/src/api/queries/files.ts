import { API } from "#/api/api";

export const uploadFile = () => {
	return {
		mutationFn: API.uploadFile,
	};
};

export const file = (fileId: string) => {
	return {
		queryKey: ["files", fileId],
		queryFn: () => API.getFile(fileId),
		// An uploaded file never changes, and refetching one would reset the
		// editors that build their state from it.
		staleTime: Number.POSITIVE_INFINITY,
	};
};
