import { Link as RouterLink } from "react-router";
import type {
	Foundation,
	FoundationOutputSnapshot,
} from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { Link } from "#/components/Link/Link";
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
import { linkToFoundationBuild } from "#/modules/navigation";
import { DATE_FORMAT, formatDateTime, timeFrom } from "#/utils/time";

type FoundationOutputSnapshotsTableProps = {
	organizationName: string;
	foundation: Foundation;
	/** Undefined while the snapshots load. */
	snapshots: readonly FoundationOutputSnapshot[] | undefined;
	/** The time publish times are relative to. Defaults to the current time. */
	now?: Date;
};

/**
 * Lists a foundation's current output snapshot and the older snapshots that
 * workspaces still use, with how many workspaces use each.
 */
export const FoundationOutputSnapshotsTable: React.FC<
	FoundationOutputSnapshotsTableProps
> = ({ organizationName, foundation, snapshots, now }) => {
	return (
		<Table aria-label="Output snapshots">
			<TableHeader>
				<TableRow>
					<TableHead className="w-[35%]">Snapshot</TableHead>
					<TableHead>Published</TableHead>
					<TableHead>Published by</TableHead>
					<TableHead>Workspaces</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				{!snapshots ? (
					<TableLoaderSkeleton rows={2}>
						<TableRowSkeleton>
							<TableCell>
								<Skeleton variant="text" className="w-32" />
							</TableCell>
							<TableCell>
								<Skeleton variant="text" className="w-24" />
							</TableCell>
							<TableCell>
								<Skeleton variant="text" className="w-16" />
							</TableCell>
							<TableCell>
								<Skeleton variant="text" className="w-6" />
							</TableCell>
						</TableRowSkeleton>
					</TableLoaderSkeleton>
				) : snapshots.length === 0 ? (
					<TableEmpty
						isCompact
						message="No output snapshots"
						description={
							foundation.status === "destroyed"
								? "The foundation was destroyed, and no workspace still uses its earlier outputs."
								: "Each successful Apply publishes a snapshot of the outputs."
						}
					/>
				) : (
					snapshots.map((snapshot) => (
						<SnapshotRow
							key={snapshot.id}
							buildLink={linkToFoundationBuild(
								organizationName,
								foundation.name,
								snapshot.build_number,
							)}
							snapshot={snapshot}
							now={now}
						/>
					))
				)}
			</TableBody>
		</Table>
	);
};

type SnapshotRowProps = Pick<FoundationOutputSnapshotsTableProps, "now"> & {
	snapshot: FoundationOutputSnapshot;
	/** The page of the Apply that published the snapshot. */
	buildLink: string;
};

const SnapshotRow: React.FC<SnapshotRowProps> = ({
	snapshot,
	buildLink,
	now,
}) => {
	return (
		<TableRow>
			<TableCell>
				<span className="flex items-center gap-2">
					<span className="font-mono text-content-primary" title={snapshot.id}>
						{snapshot.id.slice(0, 8)}
					</span>
					{snapshot.current && (
						<Badge size="sm" variant="green">
							Current
						</Badge>
					)}
				</span>
			</TableCell>
			<TableCell className="whitespace-nowrap">
				<time
					dateTime={snapshot.created_at}
					title={formatDateTime(snapshot.created_at, DATE_FORMAT.FULL_DATETIME)}
				>
					{timeFrom(snapshot.created_at, now)}
				</time>
			</TableCell>
			<TableCell className="whitespace-nowrap">
				<Link asChild showExternalIcon={false} className="pl-0">
					<RouterLink to={buildLink}>Build #{snapshot.build_number}</RouterLink>
				</Link>
			</TableCell>
			<TableCell>{snapshot.workspaces.toLocaleString("en-US")}</TableCell>
		</TableRow>
	);
};
