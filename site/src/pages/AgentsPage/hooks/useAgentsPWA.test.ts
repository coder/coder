import { renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useAgentsPWA } from "./useAgentsPWA";

const viewportContent = "width=device-width, initial-scale=1";

const stubStandalone = (standalone: boolean) => {
	vi.stubGlobal("matchMedia", (query: string) => ({
		matches: standalone && query === "(display-mode: standalone)",
		media: query,
	}));
};

describe("useAgentsPWA", () => {
	let viewport: HTMLMetaElement;

	beforeEach(() => {
		viewport = document.createElement("meta");
		viewport.name = "viewport";
		viewport.content = viewportContent;
		document.head.appendChild(viewport);
	});

	afterEach(() => {
		viewport.remove();
		vi.unstubAllGlobals();
	});

	// WCAG 1.4.4: users must be able to pinch-zoom the Agents page in a
	// browser tab.
	it("leaves the viewport zoomable in a browser tab", () => {
		stubStandalone(false);
		renderHook(() => useAgentsPWA());

		expect(viewport.content).toBe(viewportContent);
	});

	it("locks the viewport scale in the installed app until unmount", () => {
		stubStandalone(true);
		const { unmount } = renderHook(() => useAgentsPWA());

		expect(viewport.content).toBe(
			"width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no",
		);

		unmount();
		expect(viewport.content).toBe(viewportContent);
	});
});
