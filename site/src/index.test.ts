import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

describe("mobile viewport configuration", () => {
	it("resizes page content when the on-screen keyboard opens", () => {
		const indexHTML = readFileSync("index.html", "utf8");
		const viewportContent = indexHTML.match(
			/<meta\s+name="viewport"\s+content="([^"]+)"/s,
		)?.[1];

		expect(viewportContent).toContain("interactive-widget=resizes-content");
	});
});
