import { createLucideIcon } from "lucide-react";

/** The dot indicates that at least one filter is applied. */
export const ListFilterActiveIcon = createLucideIcon({
	name: "list-filter-active",
	size: 24,
	node: [
		["path", { d: "M2 5H12", key: "top-line" }],
		["path", { d: "M6 12 L18 12", key: "middle-line" }],
		["path", { d: "M9 19 L15 19", key: "bottom-line" }],
		["circle", { cx: 19, cy: 5, r: 3, key: "status-dot" }],
	],
});
