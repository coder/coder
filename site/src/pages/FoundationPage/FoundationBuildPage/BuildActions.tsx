import type { FoundationBuild } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import { isActiveFoundationBuild } from "#/modules/foundations/foundationBuildStatus";

type BuildActionsProps = {
	build: FoundationBuild;
	canCancel: boolean;
	isCanceling: boolean;
	onCancel: () => void;
	forceCancelButtonRef: React.Ref<HTMLButtonElement>;
	onOpenForceCancel: () => void;
	canPlanAgain: boolean;
	isPlanning: boolean;
	onPlanAgain: () => void;
};

/** The buttons of a build's page; nothing when no action applies. */
export const BuildActions: React.FC<BuildActionsProps> = ({
	build,
	canCancel,
	isCanceling,
	onCancel,
	forceCancelButtonRef,
	onOpenForceCancel,
	canPlanAgain,
	isPlanning,
	onPlanAgain,
}) => {
	const { status } = build.job;
	const isPlan = build.action === "plan";
	const showCancel =
		canCancel && (status === "pending" || status === "running");
	const showForceCancel =
		canCancel &&
		Boolean(build.job.worker_id) &&
		(status === "running" || status === "canceling");
	const showPlanAgain =
		canPlanAgain && isPlan && !isActiveFoundationBuild(build);

	if (!showCancel && !showForceCancel && !showPlanAgain) {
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
			{showPlanAgain && (
				<Button variant="outline" disabled={isPlanning} onClick={onPlanAgain}>
					<Spinner loading={isPlanning} />
					Plan again
				</Button>
			)}
		</div>
	);
};
