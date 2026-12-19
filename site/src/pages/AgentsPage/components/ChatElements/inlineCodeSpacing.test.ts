import { describe, expect, it } from "vitest";
import { rehypeInlineCodeSpacing } from "./inlineCodeSpacing";

type Node = {
	type: string;
	value?: string;
	tagName?: string;
	properties?: Record<string, unknown>;
	children?: Node[];
};

const text = (value: string): Node => ({ type: "text", value });
const code = (value: string): Node => ({
	type: "element",
	tagName: "code",
	properties: {},
	children: [text(value)],
});

const spacingFor = (...children: Node[]) => {
	const tree: Node = {
		type: "root",
		children: [{ type: "element", tagName: "p", properties: {}, children }],
	};
	rehypeInlineCodeSpacing()(tree);
	return children
		.filter((child) => child.tagName === "code")
		.map((child) => child.properties?.className ?? []);
};

describe("rehypeInlineCodeSpacing", () => {
	it("spaces both sides of code wrapped in parentheses", () => {
		expect(spacingFor(text("("), code("EffectiveHost"), text(")"))).toEqual([
			["ml-0.5", "mr-0.5"],
		]);
	});

	it("spaces only the side that touches punctuation", () => {
		expect(spacingFor(text("On "), code("main"), text(": ship it"))).toEqual([
			["mr-0.5"],
		]);
		expect(spacingFor(text("Run "), code("make"), text(", then test"))).toEqual(
			[["mr-0.5"]],
		);
	});

	it("leaves code next to whitespace unchanged", () => {
		expect(spacingFor(text("includes "), code("#26204"), text(" ("))).toEqual([
			[],
		]);
	});

	it("leaves code with no neighbors unchanged", () => {
		expect(spacingFor(code("main"))).toEqual([[]]);
	});
});
