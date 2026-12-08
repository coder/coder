import { createContext, useContext } from "react";

const SkipLinkTargetContext = createContext<React.RefCallback<HTMLElement>>(
	() => {},
);

/**
 * Provides the ref that registers the dashboard skip link's target. Rendered
 * by `DashboardLayout` around the page outlet.
 */
export const SkipLinkTargetProvider = SkipLinkTargetContext.Provider;

/**
 * Returns a ref that makes the element the target of "Skip to main content",
 * so the link skips page headers and filters as well as the navbar. The
 * element needs `tabIndex={-1}` to receive focus. A page should mark one
 * element; without one, the link focuses `<main>`. Outside the dashboard
 * layout the ref does nothing.
 */
export const useSkipLinkTarget = (): React.RefCallback<HTMLElement> =>
	useContext(SkipLinkTargetContext);
