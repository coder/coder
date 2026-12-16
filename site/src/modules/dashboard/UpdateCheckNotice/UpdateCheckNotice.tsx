import { SparkleIcon } from "lucide-react";
import { useEffect, useEffectEvent } from "react";
import { toast } from "#/components/Toaster/toast";
import { docs } from "#/utils/docs";

type UpdateCheckNoticeProps = {
	version: string;
	releaseNotesUrl: string;
	onDismiss: () => void;
};

// A stable id makes re-renders update the existing toast instead of stacking
// duplicates.
const UPDATE_CHECK_TOAST_ID = "update-check-notice";

/**
 * Announces an available Coder release through the shared Toaster. It renders
 * nothing itself; the toast stays until the user closes it, which calls
 * `onDismiss`.
 */
export const UpdateCheckNotice: React.FC<UpdateCheckNoticeProps> = ({
	version,
	releaseNotesUrl,
	onDismiss,
}) => {
	// onDismiss may change identity between renders; an effect event reads the
	// latest one without re-emitting the toast.
	const handleDismiss = useEffectEvent(onDismiss);

	useEffect(() => {
		// Sonner also calls onDismiss for toast.dismiss(), so the cleanup must
		// not count as the user dismissing this version.
		let superseded = false;
		toast(`Coder ${version} is now available.`, {
			id: UPDATE_CHECK_TOAST_ID,
			duration: Number.POSITIVE_INFINITY,
			icon: <SparkleIcon className="text-content-primary" />,
			description: (
				<>
					View the{" "}
					<a
						href={releaseNotesUrl}
						target="_blank"
						rel="noreferrer"
						className="text-content-link underline hover:no-underline"
					>
						release notes
					</a>{" "}
					and{" "}
					<a
						href={docs("/install/upgrade")}
						target="_blank"
						rel="noreferrer"
						className="text-content-link underline hover:no-underline"
					>
						upgrade instructions
					</a>{" "}
					for more information.
				</>
			),
			onDismiss: () => {
				if (!superseded) {
					handleDismiss();
				}
			},
		});

		return () => {
			superseded = true;
			toast.dismiss(UPDATE_CHECK_TOAST_ID);
		};
	}, [version, releaseNotesUrl]);

	return null;
};
