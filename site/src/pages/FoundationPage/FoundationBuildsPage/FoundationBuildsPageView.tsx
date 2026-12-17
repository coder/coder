import { ArrowDownIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import type { FoundationBuild } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { Spinner } from "#/components/Spinner/Spinner";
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
import { FoundationBuildStatusBadge } from "#/modules/foundations/FoundationBuildStatusBadge";
import { foundationBuildDuration } from "#/modules/foundations/foundationBuildDuration";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { foundationVersionLabel } from "#/modules/foundations/foundationVersions";
import { linkToFoundationBuild } from "#/modules/navigation";
import { timeFrom } from "#/utils/time";

type FoundationBuildsPageViewProps = {
	organizationName: string;
	foundationName: string;
	/** The loaded pages of builds, newest first. */
	builds: readonly FoundationBuild[] | undefined;
	error: unknown;
	hasNextPage: boolean;
	isFetchingNextPage: boolean;
	onLoadMore: () => void;
	now: Date;
};

/** The Builds tab: a foundation's builds, newest first, a page at a time. */
export const FoundationBuildsPageView: React.FC<
	FoundationBuildsPageViewProps
> = ({
	organizationName,
	foundationName,
	builds,
	error,
	hasNextPage,
	isFetchingNextPage,
	onLoadMore,
	now,
}) => {
	return (
		<div className="flex flex-col gap-4">
			{Boolean(error) && <ErrorAlert error={error} />}
			<Table aria-label="Builds">
				<TableHeader>
					<TableRow>
						<TableHead className="w-1/5">Build</TableHead>
						<TableHead className="w-1/5">Version</TableHead>
						<TableHead>Status</TableHead>
						<TableHead>Started by</TableHead>
						<TableHead>Created</TableHead>
						<TableHead>Duration</TableHead>
					</TableRow>
				</TableHeader>
				<TableBody>
					<BuildRows
						organizationName={organizationName}
						foundationName={foundationName}
						builds={builds}
						isLoading={!builds && !error}
						now={now}
					/>
				</TableBody>
			</Table>

			{hasNextPage && (
				<Button
					variant="outline"
					className="self-center"
					disabled={isFetchingNextPage}
					onClick={onLoadMore}
				>
					<Spinner loading={isFetchingNextPage}>
						<ArrowDownIcon />
					</Spinner>
					Load more
				</Button>
			)}
		</div>
	);
};

type BuildRowsProps = {
	organizationName: string;
	foundationName: string;
	builds: readonly FoundationBuild[] | undefined;
	isLoading: boolean;
	now: Date;
};

const BuildRows: React.FC<BuildRowsProps> = ({
	organizationName,
	foundationName,
	builds,
	isLoading,
	now,
}) => {
	if (isLoading) {
		return (
			<TableLoaderSkeleton>
				<TableRowSkeleton>
					{Array.from({ length: 6 }, (_, index) => (
						<TableCell key={index}>
							<Skeleton variant="text" width="50%" />
						</TableCell>
					))}
				</TableRowSkeleton>
			</TableLoaderSkeleton>
		);
	}

	if (!builds) {
		return <TableEmpty message="No builds could be listed." isCompact />;
	}
	if (builds.length === 0) {
		return <TableEmpty message="No builds." isCompact />;
	}

	return builds.map((build) => (
		<TableRow key={build.id}>
			<TableCell>
				<Link
					asChild
					className="pl-0 text-content-primary visited:text-content-primary"
				>
					<RouterLink
						to={linkToFoundationBuild(
							organizationName,
							foundationName,
							build.build_number,
						)}
					>
						{foundationBuildName(build)}
					</RouterLink>
				</Link>
			</TableCell>
			<TableCell>
				{foundationVersionLabel({ name: build.foundation_version_name })}
			</TableCell>
			<TableCell>
				<FoundationBuildStatusBadge status={build.job.status} />
			</TableCell>
			<TableCell>{build.initiator_name}</TableCell>
			<TableCell>{timeFrom(build.created_at, now)}</TableCell>
			<TableCell>{foundationBuildDuration(build) ?? "-"}</TableCell>
		</TableRow>
	));
};
