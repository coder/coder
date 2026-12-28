import { useEffect, useEffectEvent } from "react";

/**
 * Reports a section's unsaved state to its page from an effect, since Formik has
 * no callback for `dirty` changes. Reports false on unmount.
 */
export const useReportUnsavedChanges = (
	hasUnsavedChanges: boolean,
	onUnsavedChangesChange: ((hasUnsavedChanges: boolean) => void) | undefined,
) => {
	const report = useEffectEvent((value: boolean) => {
		onUnsavedChangesChange?.(value);
	});
	useEffect(() => {
		report(hasUnsavedChanges);
		return () => report(false);
	}, [hasUnsavedChanges]);
};
