import { useEffect, useRef } from "react";

/** How far from the end still counts as reading the newest content. */
const END_SLACK_PX = 16;

const scrollToEnd = (viewport: HTMLElement | null) => {
	if (viewport) {
		viewport.scrollTop = viewport.scrollHeight;
	}
};

/**
 * Keeps a scrolling column at its newest content as the content grows.
 * It stops when the user scrolls up, and starts again when they scroll
 * back to the end or when follow is called.
 */
export const useFollowNewest = () => {
	const viewportRef = useRef<HTMLDivElement>(null);
	const contentRef = useRef<HTMLDivElement>(null);
	const isFollowing = useRef(true);

	useEffect(() => {
		const content = contentRef.current;
		if (!content) {
			return;
		}
		const observer = new ResizeObserver(() => {
			if (isFollowing.current) {
				scrollToEnd(viewportRef.current);
			}
		});
		observer.observe(content);
		return () => observer.disconnect();
	}, []);

	return {
		viewportRef,
		contentRef,
		onScroll: (event: React.UIEvent<HTMLDivElement>) => {
			const viewport = event.currentTarget;
			const toEnd =
				viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight;
			isFollowing.current = toEnd <= END_SLACK_PX;
		},
		follow: () => {
			isFollowing.current = true;
			scrollToEnd(viewportRef.current);
		},
	};
};
