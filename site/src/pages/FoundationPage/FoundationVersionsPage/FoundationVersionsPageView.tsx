import { ArrowDownIcon, EllipsisVerticalIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import type { FoundationVersion } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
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
	/** Whether a row's menu offers a Plan of its version. */
	canPlan: boolean;
	/** Whether a row's menu offers a destroy Plan. */
	canPlanDestroy: boolean;
	isPlanning: boolean;
	onPlan: (version: FoundationVersion) => void;
	onPlanDestroy: () => void;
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
	canPlan,
	canPlanDestroy,
	isPlanning,
	onPlan,
	onPlanDestroy,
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
						{canPlan && (
							<TableHead className="w-12">
								<span className="sr-only">Actions</span>
							</TableHead>
						)}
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
							menu={
								canPlan && (
									<VersionMenu
										canPlanDestroy={canPlanDestroy}
										isPlanning={isPlanning}
										onPlan={() => onPlan(version)}
										onPlanDestroy={onPlanDestroy}
									/>
								)
							}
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
	/** The row's trailing cell, when the user may act on the version. */
	menu: React.ReactNode;
};

const FoundationVersionRow: React.FC<FoundationVersionRowProps> = ({
	version,
	filesLink,
	isLatest,
	isApplied,
	now,
	menu,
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
			{menu && <TableCell className="text-right">{menu}</TableCell>}
		</TableRow>
	);
};

type VersionMenuProps = {
	canPlanDestroy: boolean;
	isPlanning: boolean;
	onPlan: () => void;
	onPlanDestroy: () => void;
};

const VersionMenu: React.FC<VersionMenuProps> = ({
	canPlanDestroy,
	isPlanning,
	onPlan,
	onPlanDestroy,
}) => {
	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<Button size="icon" variant="subtle" aria-label="Open menu">
					<EllipsisVerticalIcon aria-hidden="true" />
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent align="end">
				<DropdownMenuItem disabled={isPlanning} onSelect={onPlan}>
					Plan
				</DropdownMenuItem>
				{canPlanDestroy && (
					<DropdownMenuItem disabled={isPlanning} onSelect={onPlanDestroy}>
						Plan a destroy
					</DropdownMenuItem>
				)}
			</DropdownMenuContent>
		</DropdownMenu>
	);
};
