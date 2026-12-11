import { onTestFinished, vi } from "vitest";

/**
 * Captures full-page navigations (`location.href = url`), which jsdom can't
 * perform. Returns a spy called with each assigned URL. Call it from a test
 * or `beforeEach`; the stub is removed when the test finishes.
 */
export const captureLocationHref = () => {
	const { origin, href } = location;
	const navigate = vi.fn<(url: string) => void>();
	vi.stubGlobal("location", {
		origin,
		get href() {
			return href;
		},
		set href(url: string) {
			navigate(url);
		},
	});
	onTestFinished(() => {
		vi.unstubAllGlobals();
	});
	return navigate;
};
