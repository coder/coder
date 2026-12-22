import { useEffect } from "react";

/** Warn before leaving the document without blocking in-app navigation. */
export const useWarnBeforeUnload = (enabled: boolean) => {
	useEffect(() => {
		if (!enabled) return;
		const onBeforeUnload = (event: BeforeUnloadEvent) => {
			event.preventDefault();
			// Older browsers also require a return value to trigger the prompt.
			return "";
		};
		window.addEventListener("beforeunload", onBeforeUnload);
		return () => {
			window.removeEventListener("beforeunload", onBeforeUnload);
		};
	}, [enabled]);
};
