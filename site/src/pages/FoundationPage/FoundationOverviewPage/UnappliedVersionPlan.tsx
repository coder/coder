import { Link as RouterLink } from "react-router";
import type { FoundationBuild } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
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
	getBuildLink: (build: FoundationBuild) => string;
	now: Date;
};

/**
 * Names the plan of the unapplied version banner, with a button to its page:
 * as one to apply when it can apply, or with why it cannot.
 */
export const UnappliedVersionPlan: React.FC<UnappliedVersionPlanProps> = ({
	reason,
	state,
	getBuildLink,
	now,
}) => {
	switch (state.type) {
		case "canApply":
			return (
				<>
					{`${foundationBuildName(state.plan)} succeeded ${timeFrom(foundationBuildFinishedAt(state.plan), now)} and can still be applied.`}
					<ReviewPlanButton plan={state.plan} link={getBuildLink(state.plan)} />
				</>
			);
		case "blocked": {
			const blockedReason = state.plan.plan_review?.blocked_reason;
			return (
				<>
					{foundationBuildName(state.plan)} can't be applied.
					{blockedReason &&
						` ${foundationPlanBlockedReasonText(blockedReason)}`}
					<ReviewPlanButton plan={state.plan} link={getBuildLink(state.plan)} />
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

type ReviewPlanButtonProps = {
	plan: FoundationBuild;
	link: string;
};

const ReviewPlanButton: React.FC<ReviewPlanButtonProps> = ({ plan, link }) => {
	return (
		<Button asChild size="sm" className="ml-3">
			<RouterLink to={link}>Review {foundationBuildName(plan)}</RouterLink>
		</Button>
	);
};
