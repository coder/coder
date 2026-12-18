import { useEffect, useRef } from "react";

type LatestAbortController = {
	start: (parent?: AbortSignal) => AbortController;
	clear: (controller: AbortController) => boolean;
	abort: () => void;
};

export const useLatestAbortController = (
	shouldAbortCurrentRequest = false,
): LatestAbortController => {
	const controllerRef = useRef<AbortController | null>(null);

	const abort = () => {
		controllerRef.current?.abort();
		controllerRef.current = null;
	};

	useEffect(() => {
		return () => {
			controllerRef.current?.abort();
			controllerRef.current = null;
		};
	}, []);

	useEffect(() => {
		if (shouldAbortCurrentRequest) {
			controllerRef.current?.abort();
			controllerRef.current = null;
		}
	}, [shouldAbortCurrentRequest]);

	return {
		start: (parent) => {
			abort();
			const controller = new AbortController();
			if (parent?.aborted) {
				controller.abort();
			} else {
				parent?.addEventListener("abort", () => controller.abort(), {
					once: true,
				});
			}
			controllerRef.current = controller;
			return controller;
		},
		clear: (controller) => {
			if (controllerRef.current !== controller) {
				return false;
			}
			controllerRef.current = null;
			return true;
		},
		abort,
	};
};
