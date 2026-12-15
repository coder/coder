import type * as TypesGen from "#/api/typesGenerated";
import type { ChatDetailError } from "./chatError";
import { getErrorTitle } from "./chatStatusHelpers";
import type { ReconnectState, RetryState, StreamState } from "./types";

type LiveStatusBase = {
	hasAccumulatedOutput: boolean;
};

const RECONNECTING_TITLE = "Reconnecting";
const RECONNECTING_MESSAGE = "Chat stream disconnected. Reconnecting…";

export type LiveStatusModel =
	| ({ phase: "idle" } & LiveStatusBase)
	| ({ phase: "starting" } & LiveStatusBase)
	| ({ phase: "streaming" } & LiveStatusBase)
	| ({ phase: "interrupting" } & LiveStatusBase)
	| ({
			phase: "retrying";
			title: string;
			kind: TypesGen.ChatErrorKind;
			message: string;
			attempt: number;
			provider?: string;
			retryingAt?: string;
	  } & LiveStatusBase)
	| ({
			phase: "reconnecting";
			title: string;
			message: string;
			attempt: number;
			delayMs: number;
			retryingAt: string;
	  } & LiveStatusBase)
	| ({
			phase: "failed";
			title: string;
			kind: ChatDetailError["kind"];
			message: string;
			detail?: string;
			provider?: string;
			statusCode?: number;
			unconfirmedRequest?: ChatDetailError;
	  } & LiveStatusBase);

export const shouldRenderLiveAssistant = (
	liveStatus: LiveStatusModel,
): boolean =>
	liveStatus.phase === "streaming" ||
	liveStatus.phase === "starting" ||
	liveStatus.phase === "interrupting" ||
	liveStatus.phase === "retrying" ||
	liveStatus.phase === "reconnecting" ||
	liveStatus.hasAccumulatedOutput;

export type DeriveLiveStatusParams = {
	streamState: StreamState | null;
	retryState: RetryState | null;
	reconnectState: ReconnectState | null;
	streamError: ChatDetailError | null;
	clientError: ChatDetailError | null;
	persistedError: ChatDetailError | null;
	isAwaitingFirstStreamChunk: boolean;
	chatStatus: TypesGen.ChatStatus | null;
};

const getHasAccumulatedOutput = (streamState: StreamState | null): boolean =>
	Boolean(streamState && streamState.blocks.length > 0);

const toReconnectingLiveStatus = (
	reconnectState: ReconnectState,
	options: { hasAccumulatedOutput?: boolean } = {},
): Extract<LiveStatusModel, { phase: "reconnecting" }> => ({
	phase: "reconnecting",
	hasAccumulatedOutput: options.hasAccumulatedOutput ?? false,
	title: RECONNECTING_TITLE,
	message: RECONNECTING_MESSAGE,
	...reconnectState,
});

const toRetryingLiveStatus = (
	retryState: RetryState,
	options: { hasAccumulatedOutput?: boolean } = {},
): Extract<LiveStatusModel, { phase: "retrying" }> => ({
	phase: "retrying",
	hasAccumulatedOutput: options.hasAccumulatedOutput ?? false,
	title: getErrorTitle(retryState.kind, "retry"),
	kind: retryState.kind,
	message: retryState.error,
	attempt: retryState.attempt,
	provider: retryState.provider,
	retryingAt: retryState.retryingAt,
});

const toFailedLiveStatus = (
	error: ChatDetailError,
	options: { hasAccumulatedOutput?: boolean } = {},
): Extract<LiveStatusModel, { phase: "failed" }> => ({
	phase: "failed",
	hasAccumulatedOutput: options.hasAccumulatedOutput ?? false,
	title: getErrorTitle(error.kind, "error"),
	kind: error.kind,
	message: error.message,
	...(error.detail ? { detail: error.detail } : {}),
	provider: error.provider,
	statusCode: error.statusCode,
});

export const deriveLiveStatus = ({
	streamState,
	retryState,
	reconnectState,
	streamError,
	clientError,
	persistedError,
	isAwaitingFirstStreamChunk,
	chatStatus,
}: DeriveLiveStatusParams): LiveStatusModel => {
	const hasAccumulatedOutput = getHasAccumulatedOutput(streamState);
	// The stream is cleared on error, so leftover blocks are stale.
	const showOutput = chatStatus === "error" ? false : hasAccumulatedOutput;

	if (retryState) {
		return toRetryingLiveStatus(retryState, {
			hasAccumulatedOutput: showOutput,
		});
	}

	// A turn failure cannot confirm whether a separate request reached the queue.
	if (streamError && clientError?.kind === "unconfirmed") {
		return {
			...toFailedLiveStatus(streamError, { hasAccumulatedOutput: showOutput }),
			unconfirmedRequest: clientError,
		};
	}

	const error = clientError ?? streamError;
	if (error) {
		return toFailedLiveStatus(error, { hasAccumulatedOutput: showOutput });
	}

	if (reconnectState) {
		return toReconnectingLiveStatus(reconnectState, {
			hasAccumulatedOutput: showOutput,
		});
	}

	// The interrupt outranks stream leftovers: while the worker drains and
	// finalizes an interruption, the transcript must not claim the agent is
	// still producing output.
	if (chatStatus === "interrupting") {
		return { phase: "interrupting", hasAccumulatedOutput };
	}

	if (isAwaitingFirstStreamChunk) {
		return { phase: "starting", hasAccumulatedOutput };
	}

	if (streamState !== null && chatStatus !== "error") {
		return { phase: "streaming", hasAccumulatedOutput };
	}

	if (persistedError) {
		return toFailedLiveStatus(persistedError, {
			hasAccumulatedOutput: showOutput,
		});
	}

	return { phase: "idle", hasAccumulatedOutput: showOutput };
};
