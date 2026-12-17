import type { FoundationBuild } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";

type BuildActionsProps = {
	build: FoundationBuild;
	canCancel: boolean;
	isCanceling: boolean;
	onCancel: () => void;
	forceCancelButtonRef: React.Ref<HTMLButtonElement>;
	onOpenForceCancel: () => void;
};

/** The buttons of a build's page; nothing when no action applies. */
export const BuildActions: React.FC<BuildActionsProps> = ({
	build,
	canCancel,
	isCanceling,
	onCancel,
	forceCancelButtonRef,
	onOpenForceCancel,
}) => {
	const { status } = build.job;
	const showCancel =
		canCancel && (status === "pending" || status === "running");
	const showForceCancel =
		canCancel &&
		Boolean(build.job.worker_id) &&
		(status === "running" || status === "canceling");

	if (!showCancel && !showForceCancel) {
		return null;
	}

	return (
		<div className="flex gap-2">
			{showCancel && (
				<Button variant="outline" disabled={isCanceling} onClick={onCancel}>
					<Spinner loading={isCanceling} />
					Cancel
				</Button>
			)}
			{showForceCancel && (
				<Button
					ref={forceCancelButtonRef}
					variant="outline"
					onClick={onOpenForceCancel}
				>
					Force cancel
				</Button>
			)}
		</div>
	);
};
