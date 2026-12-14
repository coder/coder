/** A decoded frame or its parse error, independent of the transport's event type. */
export type ParsedMessage<T> = Readonly<
	| { parsedMessage: T; parseError: undefined }
	| { parsedMessage: undefined; parseError: Error }
>;

/** Decode text frames without treating exceptions from listeners as malformed JSON. */
export function parseWebSocketMessage<T>(text: unknown): ParsedMessage<T> {
	if (typeof text !== "string") {
		return {
			parsedMessage: undefined,
			parseError: new Error("Expected a text frame"),
		};
	}
	try {
		return { parsedMessage: JSON.parse(text), parseError: undefined };
	} catch (error) {
		return {
			parsedMessage: undefined,
			parseError:
				error instanceof Error ? error : new Error("Invalid JSON frame"),
		};
	}
}
