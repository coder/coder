import { EllipsisVerticalIcon } from "lucide-react";
import type { Foundation, FoundationVersion } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { AvatarDataSkeleton } from "#/components/Avatar/AvatarDataSkeleton";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { CodeExample } from "#/components/CodeExample/CodeExample";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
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
import { getApplyBlockedReason } from "#/modules/foundations/builds";
import { formatDate } from "#/utils/time";

type FoundationVersionsPageViewProps = {
	foundation: Foundation;
	pushCommand: string;
	/** Newest first. Undefined while the versions load. */
	versions: readonly FoundationVersion[] | undefined;
	error: unknown;
	canPlan: boolean;
	canRestore: boolean;
	canApply: boolean;
	isPlanning: boolean;
	isRestoring: boolean;
	onPlan: (version: FoundationVersion) => void;
	onRestore: (version: FoundationVersion) => void;
	onApply: (version: FoundationVersion) => void;
};

/**
 * Lists a foundation's immutable versions, marking the latest and the applied
 * one, with actions to plan, apply, or restore each.
 */
export const FoundationVersionsPageView: React.FC<
	FoundationVersionsPageViewProps
> = ({ versions, error, pushCommand, ...rowProps }) => {
	const hasActions =
		rowProps.canPlan || rowProps.canRestore || rowProps.canApply;

	return (
		<div className="flex flex-col gap-6">
			<p className="m-0 max-w-3xl text-sm text-content-secondary">
				Versions are immutable. Restoring an older version copies its files into
				a new version, which you can then apply against the current
				infrastructure. It does not restore old Terraform state, so deleted
				resources and regenerated values do not come back.
			</p>

			{Boolean(error) && <ErrorAlert error={error} />}

			{(versions || !error) && (
				<Table aria-label="Versions">
					<TableHeader>
						<TableRow>
							<TableHead className="w-1/4">Version</TableHead>
							<TableHead>Message</TableHead>
							<TableHead>Created by</TableHead>
							<TableHead>Created</TableHead>
							{hasActions && (
								<TableHead className="w-1">
									<span className="sr-only">Actions</span>
								</TableHead>
							)}
						</TableRow>
					</TableHeader>
					<TableBody>
						{!versions ? (
							<VersionsTableLoader hasActions={hasActions} />
						) : versions.length === 0 ? (
							<TableEmpty
								message="No versions yet"
								description="Push Terraform files from their directory to create the first version."
								cta={<CodeExample code={pushCommand} secret={false} />}
							/>
						) : (
							versions.map((version) => (
								<VersionRow
									key={version.id}
									version={version}
									hasActions={hasActions}
									{...rowProps}
								/>
							))
						)}
					</TableBody>
				</Table>
			)}
		</div>
	);
};

type VersionRowProps = Omit<
	FoundationVersionsPageViewProps,
	"versions" | "error" | "pushCommand"
> & {
	version: FoundationVersion;
	hasActions: boolean;
};

const VersionRow: React.FC<VersionRowProps> = ({
	foundation,
	version,
	hasActions,
	canPlan,
	canRestore,
	canApply,
	isPlanning,
	isRestoring,
	onPlan,
	onRestore,
	onApply,
}) => {
	const isLatest = version.id === foundation.latest_version_id;
	const isApplied = version.id === foundation.applied_version_id;
	const applyBlockedReason = getApplyBlockedReason(foundation);
	const isApplyBlocked = applyBlockedReason !== undefined;

	return (
		<TableRow>
			<TableCell>
				<div className="flex flex-wrap items-center gap-2">
					<span className="font-mono font-semibold">{version.name}</span>
					{isLatest && (
						<Badge size="sm" variant="info">
							Latest
						</Badge>
					)}
					{isApplied && (
						<Badge size="sm" variant="green">
							Applied
						</Badge>
					)}
				</div>
			</TableCell>
			<TableCell>
				{version.message || (
					<span className="text-content-secondary">No message</span>
				)}
			</TableCell>
			<TableCell>
				<AvatarData
					title={version.created_by.username}
					avatar={
						<Avatar
							src={version.created_by.avatar_url}
							fallback={version.created_by.username}
						/>
					}
				/>
			</TableCell>
			<TableCell className="whitespace-nowrap">
				{formatDate(new Date(version.created_at), { locale: "en-US" })}
			</TableCell>
			{hasActions && (
				<TableCell className="w-1 whitespace-nowrap">
					<DropdownMenu>
						<DropdownMenuTrigger asChild>
							<Button
								size="icon-lg"
								variant="subtle"
								aria-label={`Actions for version ${version.name}`}
							>
								<EllipsisVerticalIcon aria-hidden="true" />
							</Button>
						</DropdownMenuTrigger>
						<DropdownMenuContent align="end">
							{canPlan && (
								<DropdownMenuItem
									disabled={isPlanning}
									onClick={() => onPlan(version)}
								>
									Plan this version
								</DropdownMenuItem>
							)}
							{canApply && (
								// Radix keeps disabled items out of keyboard focus, so a
								// blocked item only looks disabled and keeps its reason
								// reachable.
								<DropdownMenuItem
									aria-disabled={isApplyBlocked || undefined}
									data-disabled={isApplyBlocked ? "" : undefined}
									onSelect={(event) => {
										if (isApplyBlocked) {
											event.preventDefault();
											return;
										}
										onApply(version);
									}}
								>
									<span className="flex flex-col">
										Apply&hellip;
										{applyBlockedReason && (
											<span className="text-xs text-content-secondary">
												{applyBlockedReason}
											</span>
										)}
									</span>
								</DropdownMenuItem>
							)}
							{canRestore && !isLatest && (
								<DropdownMenuItem
									disabled={isRestoring}
									onClick={() => onRestore(version)}
								>
									Restore as a new version
								</DropdownMenuItem>
							)}
						</DropdownMenuContent>
					</DropdownMenu>
				</TableCell>
			)}
		</TableRow>
	);
};

type VersionsTableLoaderProps = {
	hasActions: boolean;
};

const VersionsTableLoader: React.FC<VersionsTableLoaderProps> = ({
	hasActions,
}) => {
	return (
		<TableLoaderSkeleton>
			<TableRowSkeleton>
				<TableCell>
					<Skeleton variant="text" width="60%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="80%" />
				</TableCell>
				<TableCell>
					<AvatarDataSkeleton />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="60%" />
				</TableCell>
				{hasActions && <TableCell />}
			</TableRowSkeleton>
		</TableLoaderSkeleton>
	);
};
