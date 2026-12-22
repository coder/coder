import { isValidElement } from "react";
// oxlint-disable-next-line eslint/no-restricted-imports -- This wrapper keeps errors and actions visible until dismissed.
import { type ExternalToast, toast as sonnerToast } from "sonner";

// Error toasts and toasts with an action stay until the user dismisses them
// so everyone has enough time to read and act on them (WCAG 2.2.1 Timing
// Adjustable). Other toasts keep Sonner's timer.
const persistentToast = {
	duration: Number.POSITIVE_INFINITY,
} satisfies ExternalToast;

const error: typeof sonnerToast.error = (message, data) =>
	sonnerToast.error(message, { ...persistentToast, ...data });

const keepWithAction =
	(show: typeof sonnerToast.success): typeof sonnerToast.success =>
	(message, data) =>
		show(message, data?.action ? { ...persistentToast, ...data } : data);

// Sonner renders a rejected promise as an error toast without calling
// toast.error, so the error result needs the persistent duration too.
const promise: typeof sonnerToast.promise = (promiseToTrack, data) => {
	if (data?.error === undefined) {
		return sonnerToast.promise(promiseToTrack, data);
	}
	const errorResult = data.error;
	return sonnerToast.promise(promiseToTrack, {
		...data,
		error: async (err: unknown) => {
			const result =
				typeof errorResult === "function"
					? await errorResult(err)
					: errorResult;
			if (
				typeof result === "object" &&
				result !== null &&
				!isValidElement(result) &&
				"message" in result
			) {
				return { ...persistentToast, ...result };
			}
			return { ...persistentToast, message: result };
		},
	});
};

export const toast: typeof sonnerToast = Object.assign(
	keepWithAction(sonnerToast),
	sonnerToast,
	{
		error,
		promise,
		success: keepWithAction(sonnerToast.success),
		info: keepWithAction(sonnerToast.info),
		warning: keepWithAction(sonnerToast.warning),
		message: keepWithAction(sonnerToast.message),
	},
);
