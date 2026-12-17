import { ChevronLeftIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import type { FoundationBuild, FoundationVersion } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { FoundationBuildStatusBadge } from "#/modules/foundations/FoundationBuildStatusBadge";
import { foundationBuildDuration } from "#/modules/foundations/foundationBuildDuration";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { foundationVersionLabel } from "#/modules/foundations/foundationVersions";
import type { QueryRead } from "#/modules/foundations/queryRead";
import { linkToFoundationBuilds } from "#/modules/navigation";
import { timeFrom } from "#/utils/time";

type FoundationBuildHeaderProps = {
	organizationName: string;
	foundationName: string;
	build: FoundationBuild;
	version: QueryRead<FoundationVersion>;
	actions: React.ReactNode;
	now: Date;
};

/** The back link, name, status and subtitle of a build's page. */
export const FoundationBuildHeader: React.FC<FoundationBuildHeaderProps> = ({
	organizationName,
	foundationName,
	build,
	version,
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
					<span>
						Version{" "}
						<span className="font-mono text-content-primary">
							<VersionLabel version={version} />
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

type VersionLabelProps = {
	version: QueryRead<FoundationVersion>;
};

const VersionLabel: React.FC<VersionLabelProps> = ({ version }) => {
	if (version.data) {
		return foundationVersionLabel(version.data);
	}
	if (version.error) {
		return "Unknown";
	}
	return <Skeleton className="inline-block" width={120} />;
};
