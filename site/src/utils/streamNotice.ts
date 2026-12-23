import { getErrorMessage } from "#/api/errors";
import { toast } from "#/components/Toaster/toast";
import type { Subscription } from "./webSocketReconnectController";

/** Rollouts and short network drops usually recover within this time. */
const OUTAGE_NOTICE_MS = 30_000;

/**
 * Show at most one toast per outage: on the first error, or OUTAGE_NOTICE_MS
 * after the first state change since the last clear. Call clear once the stream
 * delivers current data, because a server can accept a connection and then fail.
 */
export function createStreamNotice(outageMessage: string) {
	let timer: ReturnType<typeof setTimeout> | undefined;
	let toastId: string | number | undefined;

	function showOutage() {
		toastId ??= toast.error(outageMessage, {
			description: "Coder keeps trying to reconnect.",
		});
	}

	function clear() {
		clearTimeout(timer);
		timer = undefined;
		if (toastId !== undefined) toast.dismiss(toastId);
		toastId = undefined;
	}

	return {
		clear,
		showError(error: unknown, defaultMessage: string) {
			toastId ??= toast.error(getErrorMessage(error, defaultMessage));
		},
		onStateChange(state: Subscription["state"]) {
			if (state === "disposed") clear();
			else timer ??= setTimeout(showOutage, OUTAGE_NOTICE_MS);
		},
	};
}
