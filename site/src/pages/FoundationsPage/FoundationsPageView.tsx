import { PlusIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { AvatarDataSkeleton } from "#/components/Avatar/AvatarDataSkeleton";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Margins } from "#/components/Margins/Margins";
import {
	PageHeader,
	PageHeaderSubtitle,
	PageHeaderTitle,
} from "#/components/PageHeader/PageHeader";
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
import { FoundationStatusBadge } from "#/modules/foundations/FoundationStatusBadge";
import { linkToFoundation } from "#/modules/navigation";
import { timeFrom } from "#/utils/time";
import type { FoundationListError, FoundationRow } from "./foundationLists";

type FoundationsPageViewProps = {
	rows: readonly FoundationRow[];
	errors: readonly FoundationListError[];
	isLoading: boolean;
	showOrganizations: boolean;
	canCreateFoundation: boolean;
	now: Date;
};

/** The table of the foundations of every organization of the user. */
export const FoundationsPageView: React.FC<FoundationsPageViewProps> = ({
	rows,
	errors,
	isLoading,
	showOrganizations,
	canCreateFoundation,
	now,
}) => {
	return (
		<Margins className="pb-12">
			<PageHeader
				actions={
					canCreateFoundation && (
						<Button asChild size="lg">
							<RouterLink to="/foundations/new">
								<PlusIcon />
								New foundation
							</RouterLink>
						</Button>
					)
				}
			>
				<PageHeaderTitle>Foundations</PageHeaderTitle>
				<PageHeaderSubtitle>
					Shared Terraform infrastructure that templates attach to.
				</PageHeaderSubtitle>
			</PageHeader>

			<div className="flex flex-col gap-4">
				{errors.map(({ organization, error }) => (
					<Alert key={organization.id} severity="error" prominent>
						<AlertTitle>
							Unable to list the foundations of{" "}
							{organization.display_name || organization.name}.
						</AlertTitle>
						<AlertDescription>
							<ErrorText error={error} />
						</AlertDescription>
					</Alert>
				))}

				<Table aria-label="Foundations">
					<TableHeader>
						<TableRow>
							<TableHead className="w-2/5">Name</TableHead>
							{showOrganizations && <TableHead>Organization</TableHead>}
							<TableHead>Status</TableHead>
							<TableHead>Updated</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						<FoundationRows
							rows={rows}
							hasErrors={errors.length > 0}
							isLoading={isLoading}
							showOrganizations={showOrganizations}
							now={now}
						/>
					</TableBody>
				</Table>
			</div>
		</Margins>
	);
};

type ErrorTextProps = {
	error: unknown;
};

const ErrorText: React.FC<ErrorTextProps> = ({ error }) => {
	const message = getErrorMessage(error, "Something went wrong.");
	const detail = getErrorDetail(error);
	return (
		<>
			<span className="block">{message}</span>
			{detail && detail !== message && <span className="block">{detail}</span>}
		</>
	);
};

type FoundationRowsProps = {
	rows: readonly FoundationRow[];
	hasErrors: boolean;
	isLoading: boolean;
	showOrganizations: boolean;
	now: Date;
};

const FoundationRows: React.FC<FoundationRowsProps> = ({
	rows,
	hasErrors,
	isLoading,
	showOrganizations,
	now,
}) => {
	if (rows.length > 0) {
		return (
			<>
				{rows.map((row) => (
					<FoundationTableRow
						key={row.foundation.id}
						row={row}
						showOrganizations={showOrganizations}
						now={now}
					/>
				))}
				{isLoading && (
					<FoundationRowSkeleton showOrganizations={showOrganizations} />
				)}
			</>
		);
	}

	if (isLoading) {
		return (
			<TableLoaderSkeleton>
				<FoundationRowSkeleton showOrganizations={showOrganizations} />
			</TableLoaderSkeleton>
		);
	}

	return (
		<TableEmpty
			message={
				hasErrors ? "No foundations could be listed." : "No foundations."
			}
			isCompact
		/>
	);
};

type FoundationTableRowProps = {
	row: FoundationRow;
	showOrganizations: boolean;
	now: Date;
};

const FoundationTableRow: React.FC<FoundationTableRowProps> = ({
	row: { organization, foundation },
	showOrganizations,
	now,
}) => {
	const title = foundation.display_name || foundation.name;

	return (
		<TableRow>
			<TableCell>
				<AvatarData
					title={
						<Link
							asChild
							showExternalIcon={false}
							className="pl-0 font-semibold text-inherit visited:text-inherit"
						>
							<RouterLink
								to={linkToFoundation(organization.name, foundation.name)}
							>
								{title}
							</RouterLink>
						</Link>
					}
					subtitle={foundation.name}
					avatar={
						<Avatar
							size="lg"
							variant="icon"
							src={foundation.icon}
							fallback={title}
						/>
					}
				/>
			</TableCell>
			{showOrganizations && (
				<TableCell>{organization.display_name || organization.name}</TableCell>
			)}
			<TableCell>
				<FoundationStatusBadge status={foundation.status} />
			</TableCell>
			<TableCell>{timeFrom(foundation.updated_at, now)}</TableCell>
		</TableRow>
	);
};

type FoundationRowSkeletonProps = {
	showOrganizations: boolean;
};

const FoundationRowSkeleton: React.FC<FoundationRowSkeletonProps> = ({
	showOrganizations,
}) => {
	return (
		<TableRowSkeleton>
			<TableCell>
				<AvatarDataSkeleton />
			</TableCell>
			{showOrganizations && (
				<TableCell>
					<Skeleton variant="text" width="25%" />
				</TableCell>
			)}
			<TableCell>
				<Skeleton variant="text" width="25%" />
			</TableCell>
			<TableCell>
				<Skeleton variant="text" width="25%" />
			</TableCell>
		</TableRowSkeleton>
	);
};
