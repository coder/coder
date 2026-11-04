import { PlusIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import type { Foundation, Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { AvatarDataSkeleton } from "#/components/Avatar/AvatarDataSkeleton";
import { Button } from "#/components/Button/Button";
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
import { FoundationVersionName } from "#/modules/foundations/FoundationVersionName";
import { TitleLink } from "#/modules/foundations/TitleLink";
import { linkToFoundation } from "#/modules/navigation";

/** A foundation with the organization it belongs to. */
export type FoundationListItem = {
	foundation: Foundation;
	organization: Organization;
};

type FoundationsPageViewProps = {
	foundations: readonly FoundationListItem[] | undefined;
	error: unknown;
	showOrganizations: boolean;
	canCreateFoundations: boolean;
};

/** Lists the foundations the user can read across their organizations. */
export const FoundationsPageView: React.FC<FoundationsPageViewProps> = ({
	foundations,
	error,
	showOrganizations,
	canCreateFoundations,
}) => {
	const createButton = canCreateFoundations && (
		<Button asChild>
			<RouterLink to="/foundations/new">
				<PlusIcon />
				Create foundation
			</RouterLink>
		</Button>
	);

	return (
		<Margins className="pb-12">
			<PageHeader actions={createButton}>
				<PageHeaderTitle>Foundations</PageHeaderTitle>
				<PageHeaderSubtitle>
					Shared infrastructure that templates attach to and read outputs from.
				</PageHeaderSubtitle>
			</PageHeader>

			{Boolean(error) && <ErrorAlert error={error} className="mb-6" />}

			{(foundations || !error) && (
				<Table aria-label="Foundations">
					<TableHeader>
						<TableRow>
							<TableHead className="w-[35%]">Name</TableHead>
							{showOrganizations && <TableHead>Organization</TableHead>}
							<TableHead>Status</TableHead>
							<TableHead>Applied version</TableHead>
							<TableHead>Templates</TableHead>
							<TableHead>Outputs</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{!foundations ? (
							<FoundationsTableLoader showOrganizations={showOrganizations} />
						) : foundations.length === 0 ? (
							<TableEmpty
								message="No foundations yet"
								description={
									canCreateFoundations
										? "Create a foundation to manage shared infrastructure, such as networks and clusters, that templates attach to."
										: "Foundations you have access to appear here."
								}
								cta={createButton}
							/>
						) : (
							foundations.map(({ foundation, organization }) => (
								<FoundationRow
									key={foundation.id}
									foundation={foundation}
									organization={organization}
									showOrganizations={showOrganizations}
								/>
							))
						)}
					</TableBody>
				</Table>
			)}
		</Margins>
	);
};

type FoundationRowProps = FoundationListItem & {
	showOrganizations: boolean;
};

const FoundationRow: React.FC<FoundationRowProps> = ({
	foundation,
	organization,
	showOrganizations,
}) => {
	const title = foundation.display_name || foundation.name;
	const organizationLabel = organization.display_name || organization.name;
	const attachedTemplateCount = foundation.templates.filter(
		(template) => template.associated,
	).length;

	return (
		<TableRow>
			<TableCell>
				<AvatarData
					title={
						<TitleLink
							to={linkToFoundation(organization.name, foundation.name)}
						>
							{title}
						</TitleLink>
					}
					subtitle={foundation.description}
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
				<TableCell>
					<AvatarData
						title={organizationLabel}
						avatar={
							<Avatar
								variant="icon"
								src={organization.icon}
								fallback={organizationLabel}
							/>
						}
					/>
				</TableCell>
			)}
			<TableCell>
				<FoundationStatusBadge status={foundation.status} />
			</TableCell>
			<TableCell>
				<FoundationVersionName
					foundationId={foundation.id}
					versionId={foundation.applied_version_id}
				/>
			</TableCell>
			<TableCell>{attachedTemplateCount}</TableCell>
			<TableCell>{foundation.outputs.length}</TableCell>
		</TableRow>
	);
};

type FoundationsTableLoaderProps = {
	showOrganizations: boolean;
};

const FoundationsTableLoader: React.FC<FoundationsTableLoaderProps> = ({
	showOrganizations,
}) => {
	return (
		<TableLoaderSkeleton>
			<TableRowSkeleton>
				<TableCell>
					<AvatarDataSkeleton />
				</TableCell>
				{showOrganizations && (
					<TableCell>
						<AvatarDataSkeleton />
					</TableCell>
				)}
				<TableCell>
					<Skeleton variant="text" width="50%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="50%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="25%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="25%" />
				</TableCell>
			</TableRowSkeleton>
		</TableLoaderSkeleton>
	);
};
