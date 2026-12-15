import { getErrorMessage, isApiError } from "#/api/errors";
import type * as TypesGen from "#/api/typesGenerated";

export type ChatDetailError = {
	message: string;
	detail?: string;
	kind: TypesGen.ChatErrorKind | "unconfirmed";
	provider?: string;
	retryable?: boolean;
	statusCode?: number;
};

export const chatDetailErrorsEqual = (
	left: ChatDetailError | null | undefined,
	right: ChatDetailError | null | undefined,
): boolean => {
	if (left === right) {
		return true;
	}
	if (!left || !right) {
		return false;
	}
	return (
		left.kind === right.kind &&
		left.message === right.message &&
		left.detail === right.detail &&
		left.provider === right.provider &&
		left.retryable === right.retryable &&
		left.statusCode === right.statusCode
	);
};

export function isChatHookDispatchFailedResponse(
	value: unknown,
): value is TypesGen.ChatHookDispatchFailedResponse {
	return (
		typeof value === "object" &&
		value !== null &&
		"kind" in value &&
		value.kind === "hook_dispatch_failed"
	);
}

export function isChatHookDeniedResponse(
	value: unknown,
): value is TypesGen.ChatHookDeniedResponse {
	return (
		typeof value === "object" &&
		value !== null &&
		"kind" in value &&
		value.kind === "hook_denied"
	);
}

/** Distinguishes server rejections from requests whose outcome is unknown. */
export const getChatRequestError = (error: unknown): ChatDetailError => {
	if (!isApiError(error)) {
		const detail = getErrorMessage(error, "").trim();
		return {
			kind: "unconfirmed",
			message:
				"We couldn't confirm the request. Check the conversation before trying again.",
			...(detail ? { detail } : {}),
		};
	}

	const { data } = error.response;
	const detail = data.detail?.trim();
	return {
		kind:
			isChatHookDeniedResponse(data) || isChatHookDispatchFailedResponse(data)
				? data.kind
				: "generic",
		message: getErrorMessage(error, "An unexpected error occurred."),
		...(detail ? { detail } : {}),
	};
};

export const normalizeChatErrorPayload = (
	error: TypesGen.ChatError | undefined,
): ChatDetailError | undefined => {
	const message = error?.message?.trim();
	if (!message) {
		return undefined;
	}
	const detail = error?.detail?.trim();
	const statusCode =
		typeof error?.status_code === "number" && error.status_code > 0
			? error.status_code
			: undefined;
	return {
		message,
		kind: error?.kind ?? "generic",
		provider: error?.provider?.trim() || undefined,
		retryable: error?.retryable,
		statusCode,
		...(detail ? { detail } : {}),
	};
};

export const getPersistedDetailError = ({
	chatStatus,
	chatRecord,
	cachedError,
}: {
	chatStatus: TypesGen.ChatStatus | null;
	chatRecord: TypesGen.Chat | undefined;
	cachedError: ChatDetailError | undefined;
}): ChatDetailError | undefined => {
	if (chatStatus !== "error") {
		return undefined;
	}
	if (cachedError) {
		return cachedError;
	}
	return normalizeChatErrorPayload(chatRecord?.last_error);
};
