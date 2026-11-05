import type {
	Foundation,
	FoundationOutputSnapshot,
	FoundationStatus,
} from "#/api/typesGenerated";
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
import { DATE_FORMAT, formatDateTime, relativeTime } from "#/utils/time";

const emptySnapshotsDescription = (status: FoundationStatus): string => {
	if (status === "destroyed") {
		return "The foundation was destroyed, and no workspace still uses its earlier outputs.";
	}
	return "Each successful Apply publishes a snapshot of the outputs.";
};

type FoundationOutputSnapshotsTableProps = {
	foundation: Foundation;
	/** Undefined while the snapshots load. */
	snapshots: readonly FoundationOutputSnapshot[] | undefined;
};

/**
 * Lists a foundation's current output snapshot and the older snapshots that
 * workspaces still use, with how many workspaces use each.
 */
export const FoundationOutputSnapshotsTable: React.FC<
	FoundationOutputSnapshotsTableProps
> = ({ foundation, snapshots }) => {
	return (
		<Table aria-label="Output snapshots">
			<TableHeader>
				<TableRow>
					<TableHead className="w-[35%]">Snapshot</TableHead>
					<TableHead>Published</TableHead>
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
								<Skeleton variant="text" className="w-6" />
							</TableCell>
						</TableRowSkeleton>
					</TableLoaderSkeleton>
				) : snapshots.length === 0 ? (
					<TableEmpty
						isCompact
						message="No output snapshots"
						description={emptySnapshotsDescription(foundation.status)}
					/>
				) : (
					snapshots.map((snapshot) => (
						<SnapshotRow key={snapshot.id} snapshot={snapshot} />
					))
				)}
			</TableBody>
		</Table>
	);
};

type SnapshotRowProps = {
	snapshot: FoundationOutputSnapshot;
};

const SnapshotRow: React.FC<SnapshotRowProps> = ({ snapshot }) => {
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
					{relativeTime(snapshot.created_at)}
				</time>
			</TableCell>
			<TableCell>{snapshot.workspaces.toLocaleString("en-US")}</TableCell>
		</TableRow>
	);
};
