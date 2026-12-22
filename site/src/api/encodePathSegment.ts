/**
 * Encodes one URL path segment.
 * @throws {Error} on `.` and `..`, which browsers resolve even when percent-encoded.
 */
export const encodePathSegment = (value: string | number): string => {
	const segment = String(value);
	if (segment === "." || segment === "..") {
		throw new Error(`Invalid URL path segment: ${segment}`);
	}
	return encodeURIComponent(segment);
};
