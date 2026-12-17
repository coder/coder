import { Link as RouterLink } from "react-router";
import type { FoundationBuild } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { isActiveFoundationBuild } from "#/modules/foundations/foundationBuildStatus";
import type { QueryRead } from "#/modules/foundations/queryRead";
import { linkToFoundationBuild } from "#/modules/navigation";

type BuildActionsProps = {
	organizationName: string;
	foundationName: string;
	build: FoundationBuild;
	reviewedPlan: QueryRead<FoundationBuild> | undefined;
	canCancel: boolean;
	isCanceling: boolean;
	onCancel: () => void;
	forceCancelButtonRef: React.Ref<HTMLButtonElement>;
	onOpenForceCancel: () => void;
	canPlanAgain: boolean;
	isPlanning: boolean;
	onPlanAgain: () => void;
	canApplyFoundation: boolean;
	applyButtonRef: React.Ref<HTMLButtonElement>;
	onOpenApplyDialog: () => void;
};

/** The buttons of a build's page; nothing when no action applies. */
export const BuildActions: React.FC<BuildActionsProps> = ({
	organizationName,
	foundationName,
	build,
	reviewedPlan,
	canCancel,
	isCanceling,
	onCancel,
	forceCancelButtonRef,
	onOpenForceCancel,
	canPlanAgain,
	isPlanning,
	onPlanAgain,
	canApplyFoundation,
	applyButtonRef,
	onOpenApplyDialog,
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
	const showApply = canApplyFoundation && isPlan;
	const plan = reviewedPlan?.data;

	if (
		!showCancel &&
		!showForceCancel &&
		!showPlanAgain &&
		!showApply &&
		!plan
	) {
		return null;
	}

	return (
		<div className="flex gap-2">
			{plan && (
				<Button asChild variant="outline">
					<RouterLink
						to={linkToFoundationBuild(
							organizationName,
							foundationName,
							plan.build_number,
						)}
					>
						View {foundationBuildName(plan)}
					</RouterLink>
				</Button>
			)}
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
			{showApply && (
				<Button
					ref={applyButtonRef}
					disabled={!build.plan_review?.can_apply}
					onClick={onOpenApplyDialog}
				>
					{build.plan_mode === "destroy" ? "Destroy" : "Apply this plan"}
				</Button>
			)}
		</div>
	);
};
