import { ArrowDownIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import type { FoundationVersion } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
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
import { TableLoader } from "#/components/TableLoader/TableLoader";
import { foundationVersionLabel } from "#/modules/foundations/foundationVersions";
import { timeFrom } from "#/utils/time";

type FoundationVersionsPageViewProps = {
	versions: readonly FoundationVersion[] | undefined;
	error: unknown;
	latestVersionId: string | undefined;
	appliedVersionId: string | undefined;
	appliedBuildError: unknown;
	getFilesLink: (version: FoundationVersion) => string;
	hasMore: boolean;
	isLoadingMore: boolean;
	onLoadMore: () => void;
	now: Date;
};

/** The Versions tab's table of versions, newest first, a page at a time. */
export const FoundationVersionsPageView: React.FC<
	FoundationVersionsPageViewProps
> = ({
	versions,
	error,
	latestVersionId,
	appliedVersionId,
	appliedBuildError,
	getFilesLink,
	hasMore,
	isLoadingMore,
	onLoadMore,
	now,
}) => {
	if (error && !versions) {
		return <ErrorAlert error={error} />;
	}

	const shownError = error ?? appliedBuildError;
	return (
		<div className="flex flex-col gap-4">
			{Boolean(shownError) && <ErrorAlert error={shownError} />}
			<Table aria-label="Versions">
				<TableHeader>
					<TableRow>
						<TableHead className="w-24">Number</TableHead>
						<TableHead className="w-1/3">Version</TableHead>
						<TableHead className="w-1/3">Message</TableHead>
						<TableHead>Created</TableHead>
					</TableRow>
				</TableHeader>
				<TableBody>
					{versions === undefined && <TableLoader />}
					{versions?.length === 0 && (
						<TableEmpty message="No versions." isCompact />
					)}
					{versions?.map((version) => (
						<FoundationVersionRow
							key={version.id}
							version={version}
							filesLink={getFilesLink(version)}
							isLatest={version.id === latestVersionId}
							isApplied={version.id === appliedVersionId}
							now={now}
						/>
					))}
				</TableBody>
			</Table>
			{hasMore && (
				<Button
					variant="outline"
					className="self-center"
					disabled={isLoadingMore}
					onClick={onLoadMore}
				>
					<Spinner loading={isLoadingMore}>
						<ArrowDownIcon />
					</Spinner>
					Load more
				</Button>
			)}
		</div>
	);
};

type FoundationVersionRowProps = {
	version: FoundationVersion;
	filesLink: string;
	isLatest: boolean;
	isApplied: boolean;
	now: Date;
};

const FoundationVersionRow: React.FC<FoundationVersionRowProps> = ({
	version,
	filesLink,
	isLatest,
	isApplied,
	now,
}) => {
	return (
		<TableRow>
			<TableCell className="text-content-secondary">
				{version.version_number}
			</TableCell>
			<TableCell>
				<div className="flex items-center gap-2">
					<Link
						asChild
						showExternalIcon={false}
						className="pl-0 text-content-primary visited:text-content-primary"
					>
						<RouterLink to={filesLink}>
							{foundationVersionLabel(version)}
						</RouterLink>
					</Link>
					{isLatest && <Badge>Latest</Badge>}
					{isApplied && <Badge variant="green">Applied</Badge>}
				</div>
			</TableCell>
			<TableCell className="text-content-secondary">
				{version.message || "No message"}
			</TableCell>
			<TableCell className="text-content-secondary">
				{timeFrom(version.created_at, now)}
			</TableCell>
		</TableRow>
	);
};
