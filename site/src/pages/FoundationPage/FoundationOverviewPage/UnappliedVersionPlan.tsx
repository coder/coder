import { Skeleton } from "#/components/Skeleton/Skeleton";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { foundationBuildFinishedAt } from "#/modules/foundations/foundationBuildStatus";
import { foundationPlanBlockedReasonText } from "#/modules/foundations/foundationPlanBlockedReason";
import { timeFrom } from "#/utils/time";
import type {
	UnappliedVersionPlanState,
	UnappliedVersionReason,
} from "./overview";

type UnappliedVersionPlanProps = {
	reason: UnappliedVersionReason;
	state: UnappliedVersionPlanState;
	now: Date;
};

/** Names the plan of the unapplied version banner, or why it cannot apply. */
export const UnappliedVersionPlan: React.FC<UnappliedVersionPlanProps> = ({
	reason,
	state,
	now,
}) => {
	switch (state.type) {
		case "canApply":
			return `${foundationBuildName(state.plan)} succeeded ${timeFrom(foundationBuildFinishedAt(state.plan), now)} and can still be applied.`;
		case "blocked": {
			const blockedReason = state.plan.plan_review?.blocked_reason;
			return (
				<>
					{`${foundationBuildName(state.plan)} can't be applied.`}
					{blockedReason &&
						` ${foundationPlanBlockedReasonText(blockedReason)}`}
				</>
			);
		}
		case "noPlan":
			return reason === "noApply"
				? "Run a plan of the latest version to review its changes."
				: "Run a plan of it to review its changes.";
		case "loading":
			return <Skeleton variant="text" width={240} />;
		case "planReadFailed":
		case "buildsReadFailed":
			return null;
	}
};
