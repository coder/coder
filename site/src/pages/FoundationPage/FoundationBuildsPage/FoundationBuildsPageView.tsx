import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { AvatarDataSkeleton } from "#/components/Avatar/AvatarDataSkeleton";
import { Badge } from "#/components/Badge/Badge";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import {
	TableLoaderSkeleton,
	TableRowSkeleton,
} from "#/components/TableLoader/TableLoader";
import {
	foundationBuildActionLabels,
	getFoundationBuildStateLabel,
} from "#/modules/foundations/builds";
import { FoundationVersionName } from "#/modules/foundations/FoundationVersionName";
import { TitleLink } from "#/modules/foundations/TitleLink";
import { linkToFoundationBuild } from "#/modules/navigation";
import { JobStatusIndicator } from "#/modules/provisioners/JobStatusIndicator";
import { formatDate } from "#/utils/time";

type FoundationBuildsPageViewProps = {
	foundation: Foundation;
	organizationName: string;
	/** Newest first. Undefined while the builds load. */
	builds: readonly FoundationBuild[] | undefined;
	error: unknown;
};

/** Lists a foundation's Plans, Applies, and Destroys, newest first. */
export const FoundationBuildsPageView: React.FC<
	FoundationBuildsPageViewProps
> = ({ foundation, organizationName, builds, error }) => {
	return (
		<div className="flex flex-col gap-6">
			{Boolean(error) && <ErrorAlert error={error} />}

			{(builds || !error) && (
				<Table aria-label="Builds">
					<TableHeader>
						<TableRow>
							<TableHead>Build</TableHead>
							<TableHead>Action</TableHead>
							<TableHead>Status</TableHead>
							<TableHead>State</TableHead>
							<TableHead>Version</TableHead>
							<TableHead>Initiated by</TableHead>
							<TableHead>Created</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{!builds ? (
							<BuildsTableLoader />
						) : builds.length === 0 ? (
							<TableEmpty
								message="No builds yet"
								description="Plan or apply a version to start a build."
							/>
						) : (
							builds.map((build) => (
								<TableRow key={build.id}>
									<TableCell>
										<TitleLink
											to={linkToFoundationBuild(
												organizationName,
												foundation.name,
												build.build_number,
											)}
										>
											Build #{build.build_number}
										</TitleLink>
									</TableCell>
									<TableCell>
										{foundationBuildActionLabels[build.action]}
									</TableCell>
									<TableCell>
										<JobStatusIndicator status={build.job.status} />
									</TableCell>
									<TableCell>
										<FoundationBuildStateCell build={build} />
									</TableCell>
									<TableCell>
										<FoundationVersionName
											foundationId={foundation.id}
											versionId={build.foundation_version_id}
										/>
									</TableCell>
									<TableCell>
										<AvatarData
											title={build.initiator.username}
											avatar={
												<Avatar
													src={build.initiator.avatar_url}
													fallback={build.initiator.username}
												/>
											}
										/>
									</TableCell>
									<TableCell className="whitespace-nowrap">
										{formatDate(new Date(build.created_at), {
											locale: "en-US",
										})}
									</TableCell>
								</TableRow>
							))
						)}
					</TableBody>
				</Table>
			)}
		</div>
	);
};

type FoundationBuildStateCellProps = {
	build: FoundationBuild;
};

const FoundationBuildStateCell: React.FC<FoundationBuildStateCellProps> = ({
	build,
}) => {
	const label = getFoundationBuildStateLabel(build);
	if (!build.state_disposition) {
		return <span className="text-content-secondary">{label}</span>;
	}
	return (
		<Badge
			size="sm"
			variant={
				build.state_disposition === "unknown" ? "destructive" : "default"
			}
		>
			{label}
		</Badge>
	);
};

const BuildsTableLoader: React.FC = () => {
	return (
		<TableLoaderSkeleton>
			<TableRowSkeleton>
				<TableCell>
					<Skeleton variant="text" width="60%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="40%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="50%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="40%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="60%" />
				</TableCell>
				<TableCell>
					<AvatarDataSkeleton />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="60%" />
				</TableCell>
			</TableRowSkeleton>
		</TableLoaderSkeleton>
	);
};
