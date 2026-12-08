import { vi } from "vitest";

class MockIntersectionObserver {
	observe = vi.fn();
	disconnect = vi.fn();
	unobserve = vi.fn();
}

/**
 * dnd-kit uses browser APIs that jsdom lacks. `spyOn` cannot stub a missing
 * member, so this adds them and returns the function that removes them. Pass
 * it to `beforeEach`.
 */
export const stubDragDom = () => {
	vi.stubGlobal("IntersectionObserver", MockIntersectionObserver);
	const stubs = [
		[document, { getAnimations: () => [], elementFromPoint: () => null }],
		[
			Element.prototype,
			{
				getAnimations: () => [],
				animate: () => ({ finished: Promise.resolve() }),
			},
		],
	] as const;
	for (const [target, members] of stubs) {
		Object.assign(target, members);
	}
	return () => {
		for (const [target, members] of stubs) {
			for (const key of Object.keys(members)) {
				Reflect.deleteProperty(target, key);
			}
		}
		vi.unstubAllGlobals();
	};
};

/**
 * jsdom has no layout. dnd-kit measures the dragged element on each move to
 * find the target under it, so its box follows dnd-kit's --dnd-* properties.
 * `layout` gives the box of every other element. Restore it with
 * `vi.restoreAllMocks()`.
 */
export const mockDragLayout = (layout: (element: Element) => DOMRect) => {
	vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
		function (this: Element) {
			if (!(this instanceof HTMLElement) || !this.dataset.dndDragging) {
				return layout(this);
			}
			const px = (name: string) =>
				Number.parseFloat(this.style.getPropertyValue(`--dnd-${name}`)) || 0;
			const [, translateY = "0"] = this.style
				.getPropertyValue("--dnd-translate")
				.split(" ");
			return DOMRect.fromRect({
				x: px("left"),
				y: px("top") + Number.parseFloat(translateY),
				width: px("width"),
				height: px("height"),
			});
		},
	);
};
