import { useLayoutEffect, useState } from "react";
import { parseURL } from "#/utils/uri";

/**
 * A frame that a Content-Security-Policy `frame-src` directive on the
 * dashboard page blocked.
 */
export type FrameBlock = {
	src: string;
	origin: string;
	onlyByCoderPolicy: boolean;
};

/**
 * Returns the block when the page's CSP blocked a frame that loads `src`.
 * The page's CSP does not change until the page reloads, so a block stays
 * until `src` changes. Firefox does not report enough to tell which frame a
 * policy blocked, so the hook returns no block there.
 */
export const useFrameBlock = (
	src: string | undefined,
): FrameBlock | undefined => {
	const [block, setBlock] = useState<FrameBlock>();

	// A layout effect subscribes in the commit that inserts the frame, before
	// the browser can report a violation for the frame's first navigation.
	useLayoutEffect(() => {
		if (src === undefined) {
			return;
		}
		const url = parseURL(src, location.href);
		if (url === undefined) {
			return;
		}
		url.hash = "";
		const onViolation = (event: SecurityPolicyViolationEvent) => {
			// Browsers report a blocked cross-origin frame as its origin, and a
			// same-origin frame as its URL without the fragment. Matching a URL
			// by its origin would also block the other frames on that origin.
			if (
				event.effectiveDirective !== "frame-src" ||
				event.disposition !== "enforce" ||
				(event.blockedURI !== url.origin &&
					parseURL(event.blockedURI)?.href !== url.href)
			) {
				return;
			}
			// In Firefox, frame content can cause a report that names another
			// frame's URL (the URL before a blocked redirect). Firefox names no
			// script, so this drops its reports. Chromium's script name can be
			// forged, but its blocked URL is always the one the policy refused.
			if (parseURL(event.sourceFile)?.origin !== location.origin) {
				return;
			}
			// Coder's CSP always has this report-uri. A policy that a reverse
			// proxy adds does not.
			const byCoderPolicy = event.originalPolicy.includes(
				"/api/v2/csp/reports",
			);
			// Each blocking policy reports its own violation. Keep a reverse
			// proxy's block, because a reload cannot fix it.
			setBlock((prev) => ({
				src,
				origin: url.origin,
				onlyByCoderPolicy:
					byCoderPolicy && (prev?.src !== src || prev.onlyByCoderPolicy),
			}));
		};
		document.addEventListener("securitypolicyviolation", onViolation);
		return () =>
			document.removeEventListener("securitypolicyviolation", onViolation);
	}, [src]);

	return block?.src === src ? block : undefined;
};
