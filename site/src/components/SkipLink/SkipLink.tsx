import { useId, useRef } from "react";

/** The id and ref a skip link's target element receives. */
type SkipLinkTarget<T extends HTMLElement = HTMLElement> = {
	id: string;
	ref: React.RefObject<T | null>;
};

/**
 * Returns the id and ref to spread onto a skip link's target element. Pass an
 * id only when the target needs a stable one; otherwise one is generated.
 */
export const useSkipLinkTarget = <T extends HTMLElement>(
	id?: string,
): SkipLinkTarget<T> => {
	const generatedId = useId();
	const ref = useRef<T>(null);
	return { id: id ?? generatedId, ref };
};

type SkipLinkProps = {
	/** From `useSkipLinkTarget`. The target element must be focusable. */
	target: SkipLinkTarget;
	children: React.ReactNode;
};

/**
 * A link that stays visually hidden until it receives keyboard focus, then
 * moves focus to its target so keyboard users can bypass repeated content
 * (WCAG 2.4.1). Render it before the content it skips.
 */
export const SkipLink: React.FC<SkipLinkProps> = ({ target, children }) => {
	return (
		<a
			href={`#${target.id}`}
			onClick={(e) => {
				// Focus the target directly instead of following the fragment, so
				// the URL stays unchanged.
				e.preventDefault();
				target.ref.current?.focus();
			}}
			className="sr-only focus-visible:not-sr-only focus-visible:absolute focus-visible:z-50 focus-visible:p-4 focus-visible:bg-surface-primary focus-visible:text-content-primary"
		>
			{children}
		</a>
	);
};
