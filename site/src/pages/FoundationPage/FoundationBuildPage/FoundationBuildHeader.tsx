import { ChevronLeftIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import type { FoundationBuild } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { FoundationBuildStatusBadge } from "#/modules/foundations/FoundationBuildStatusBadge";
import { foundationBuildDuration } from "#/modules/foundations/foundationBuildDuration";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { foundationVersionLabel } from "#/modules/foundations/foundationVersions";
import type { QueryRead } from "#/modules/foundations/queryRead";
import {
	linkToFoundationBuild,
	linkToFoundationBuilds,
} from "#/modules/navigation";
import { timeFrom } from "#/utils/time";

type FoundationBuildHeaderProps = {
	organizationName: string;
	foundationName: string;
	build: FoundationBuild;
	/** For an Apply or Destroy: the read of the Plan it runs. */
	reviewedPlan: QueryRead<FoundationBuild> | undefined;
	actions: React.ReactNode;
	now: Date;
};

/** The back link, name, status and subtitle of a build's page. */
export const FoundationBuildHeader: React.FC<FoundationBuildHeaderProps> = ({
	organizationName,
	foundationName,
	build,
	reviewedPlan,
	actions,
	now,
}) => {
	const duration = foundationBuildDuration(build);

	return (
		<div className="flex flex-wrap items-start justify-between gap-4">
			<div className="flex flex-col gap-2">
				<Button asChild variant="subtle" size="sm" className="self-start">
					<RouterLink
						to={linkToFoundationBuilds(organizationName, foundationName)}
					>
						<ChevronLeftIcon aria-hidden="true" />
						Builds
					</RouterLink>
				</Button>
				<div className="flex items-center gap-2">
					<h2 className="m-0 text-2xl font-semibold text-content-primary">
						{foundationBuildName(build)}
					</h2>
					<FoundationBuildStatusBadge status={build.job.status} />
				</div>
				<div className="flex flex-wrap items-center gap-x-2 text-sm text-content-secondary">
					{reviewedPlan && (
						<>
							<span>
								Runs{" "}
								<ReviewedPlanLink
									organizationName={organizationName}
									foundationName={foundationName}
									reviewedPlan={reviewedPlan}
								/>
							</span>
							<span aria-hidden="true">·</span>
						</>
					)}
					<span>
						{reviewedPlan ? "version" : "Version"}{" "}
						<span className="font-mono text-content-primary">
							{foundationVersionLabel({ name: build.foundation_version_name })}
						</span>
					</span>
					<span aria-hidden="true">·</span>
					<span>
						started by{" "}
						<span className="font-semibold text-content-primary">
							{build.initiator_name}
						</span>{" "}
						{timeFrom(build.created_at, now)}
					</span>
					{duration && (
						<>
							<span aria-hidden="true">·</span>
							<span>took {duration}</span>
						</>
					)}
				</div>
			</div>
			{actions}
		</div>
	);
};

type ReviewedPlanLinkProps = {
	organizationName: string;
	foundationName: string;
	reviewedPlan: QueryRead<FoundationBuild>;
};

const ReviewedPlanLink: React.FC<ReviewedPlanLinkProps> = ({
	organizationName,
	foundationName,
	reviewedPlan,
}) => {
	if (reviewedPlan.data) {
		return (
			<Link
				asChild
				className="pl-0 font-semibold text-content-primary visited:text-content-primary"
			>
				<RouterLink
					to={linkToFoundationBuild(
						organizationName,
						foundationName,
						reviewedPlan.data.build_number,
					)}
				>
					{foundationBuildName(reviewedPlan.data)}
				</RouterLink>
			</Link>
		);
	}
	if (reviewedPlan.error) {
		return "Unknown";
	}
	return <Skeleton variant="text" className="inline-block" width={80} />;
};
