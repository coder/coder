import { useState } from "react";

/**
 * Whether any child of the observed element is cut off. ResizeObserver fires
 * once on observe, which doubles as the first check. Text that changes needs
 * a key on the observed element, so the new text is observed again.
 */
export const useIsTruncated = () => {
	const [isTruncated, setIsTruncated] = useState(false);
	const observe = (element: HTMLElement | null) => {
		if (!element) {
			return;
		}
		const observer = new ResizeObserver(() => {
			setIsTruncated(
				[...element.children].some(
					(child) => child.scrollWidth > child.clientWidth,
				),
			);
		});
		observer.observe(element);
		return () => observer.disconnect();
	};
	return { isTruncated, observe };
};
