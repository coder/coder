import { Link as RouterLink } from "react-router";
import type { FoundationBuild } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { Link } from "#/components/Link/Link";
import { BannerText } from "#/modules/foundations/BannerText";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { foundationPlanBlockedReasonText } from "#/modules/foundations/foundationPlanBlockedReason";

type PlanBannerProps = {
	/** A Plan whose job has finished. */
	plan: FoundationBuild;
	/**
	 * The finished Apply or Destroy, taken by a provisioner, that ran the Plan;
	 * undefined while the Plan can still apply.
	 */
	ranBy: FoundationBuild | undefined;
	getBuildLink: (build: FoundationBuild) => string;
};

/** Whether a finished Plan can be applied, and why not when it cannot. */
export const PlanBanner: React.FC<PlanBannerProps> = ({
	plan,
	ranBy,
	getBuildLink,
}) => {
	if (plan.job.status === "failed") {
		return (
			<Alert severity="error" prominent>
				<BannerText title="This plan can't be applied." />
				{plan.job.error && (
					<pre className="m-0 mt-2 whitespace-pre-wrap text-xs text-highlight-red">
						{plan.job.error}
					</pre>
				)}
			</Alert>
		);
	}
	if (plan.job.status !== "succeeded") {
		return (
			<Alert>
				<BannerText title="This plan was canceled." />
			</Alert>
		);
	}
	if (ranBy) {
		return (
			<Alert>
				<BannerText
					title={
						<>
							{ranBy.action === "apply" ? "Applied by" : "Run by"}{" "}
							<Link asChild className="pl-0">
								<RouterLink to={getBuildLink(ranBy)}>
									{foundationBuildName(ranBy)}
								</RouterLink>
							</Link>
							.
						</>
					}
				/>
			</Alert>
		);
	}
	if (plan.plan_review?.can_apply) {
		return (
			<Alert severity="success">
				<BannerText title="This plan can be applied.">
					No apply or destroy has finished since it ran.
				</BannerText>
			</Alert>
		);
	}

	const reason = plan.plan_review?.blocked_reason;
	if (reason === "stale") {
		return (
			<Alert severity="warning">
				<BannerText title="A new plan is needed before this plan can be applied." />
			</Alert>
		);
	}
	return (
		<Alert severity="warning">
			<BannerText title="This plan can't be applied.">
				{reason && foundationPlanBlockedReasonText(reason)}
			</BannerText>
		</Alert>
	);
};
