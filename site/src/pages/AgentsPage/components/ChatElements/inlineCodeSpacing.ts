type HastNode = {
	type: string;
	value?: string;
	tagName?: string;
	properties?: Record<string, unknown>;
	children?: HastNode[];
};

const leadingClassName = "ml-0.5";
const trailingClassName = "mr-0.5";

const touchesText = (node: HastNode | undefined, edge: "start" | "end") => {
	if (node?.type !== "text" || !node.value) {
		return false;
	}
	const char = edge === "end" ? node.value.at(-1) : node.value[0];
	return char !== undefined && /\S/.test(char);
};

const addClassName = (node: HastNode, className: string) => {
	const existing = node.properties?.className;
	const classNames = Array.isArray(existing)
		? existing
		: typeof existing === "string"
			? existing.split(/\s+/).filter(Boolean)
			: [];
	node.properties = {
		...node.properties,
		className: [...classNames, className],
	};
};

const spaceInlineCode = (parent: HastNode) => {
	const children = parent.children;
	if (!children) {
		return;
	}
	for (const [index, child] of children.entries()) {
		if (child.tagName === "code" && parent.tagName !== "pre") {
			if (touchesText(children[index - 1], "end")) {
				addClassName(child, leadingClassName);
			}
			if (touchesText(children[index + 1], "start")) {
				addClassName(child, trailingClassName);
			}
		}
		spaceInlineCode(child);
	}
};

/** Adds a margin to inline code on each side that touches non-space text. */
export const rehypeInlineCodeSpacing = () => (tree: HastNode) => {
	spaceInlineCode(tree);
};
