/** The decoded JSON value of a WebSocket frame or the error that prevented decoding. */
export type ParsedMessage<T> = Readonly<
	| { parsedMessage: T; parseError: undefined }
	| { parsedMessage: undefined; parseError: Error }
>;

/** Parse a JSON text frame, returning a parse error for non-text or malformed input. */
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
