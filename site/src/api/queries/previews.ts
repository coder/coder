import { API } from "#/api/api";
import type { AppPreviewSignInRequest } from "#/api/typesGenerated";

export const previewAddressKey = (
	workspaceId: string,
	request?: AppPreviewSignInRequest,
) =>
	request
		? (["previews", "address", workspaceId, request] as const)
		: (["previews", "address", workspaceId] as const);

/** Where a preview loads in the request's region. Fetching it mints no key. */
export const previewAddress = (
	workspaceId: string,
	request: AppPreviewSignInRequest,
) => ({
	queryKey: previewAddressKey(workspaceId, request),
	queryFn: () => API.experimental.getPreviewAddress(workspaceId, request),
});

/** Signs the browser in to a preview's host, which mints an API key. */
export const previewSignIn = (workspaceId: string) => ({
	mutationFn: (request: AppPreviewSignInRequest) =>
		API.experimental.signInToPreview(workspaceId, request),
});
