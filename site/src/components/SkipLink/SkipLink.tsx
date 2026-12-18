type SkipLinkProps = {
	/** The id of the element that receives focus. It must be focusable. */
	targetId: string;
	children: React.ReactNode;
};

/**
 * A link that stays visually hidden until it receives keyboard focus, then
 * moves focus to `targetId` so keyboard users can bypass repeated content
 * (WCAG 2.4.1). Render it before the content it skips.
 */
export const SkipLink: React.FC<SkipLinkProps> = ({ targetId, children }) => {
	return (
		<a
			href={`#${targetId}`}
			onClick={(e) => {
				// Focus the target directly instead of following the fragment, so
				// the URL stays unchanged.
				e.preventDefault();
				document.getElementById(targetId)?.focus();
			}}
			className="sr-only focus-visible:not-sr-only focus-visible:absolute focus-visible:z-50 focus-visible:p-4 focus-visible:bg-surface-primary focus-visible:text-content-primary"
		>
			{children}
		</a>
	);
};
