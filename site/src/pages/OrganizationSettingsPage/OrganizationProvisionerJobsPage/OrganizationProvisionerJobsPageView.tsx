import { XIcon } from "lucide-react";
import { useId } from "react";
import type {
	Organization,
	ProvisionerJob,
	ProvisionerJobStatus,
} from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import {
	Select,
	SelectContent,
	SelectGroup,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderDocsLink,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import {
	StatusIndicator,
	StatusIndicatorDot,
	type StatusIndicatorProps,
} from "#/components/StatusIndicator/StatusIndicator";
import {
	Table,
	TableBody,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableLoader } from "#/components/TableLoader/TableLoader";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { docs } from "#/utils/docs";
import { pageTitle } from "#/utils/page";
import { JobRow } from "./JobRow";

const variantByStatus: Record<
	ProvisionerJobStatus,
	StatusIndicatorProps["variant"]
> = {
	succeeded: "success",
	failed: "failed",
	pending: "pending",
	running: "pending",
	canceling: "pending",
	canceled: "inactive",
	unknown: "inactive",
};

const StatusFilters: ProvisionerJobStatus[] = [
	"succeeded",
	"pending",
	"running",
	"canceling",
	"canceled",
	"failed",
	"unknown",
];

type JobProvisionersFilter = {
	status: string;
	ids: string;
};

type OrganizationProvisionerJobsPageViewProps = {
	jobs: ProvisionerJob[] | undefined;
	organization: Organization | undefined;
	error: unknown;
	filter: JobProvisionersFilter;
	onRetry: () => void;
	onFilterChange: (filter: JobProvisionersFilter) => void;
};

const OrganizationProvisionerJobsPageView: React.FC<
	OrganizationProvisionerJobsPageViewProps
> = ({ jobs, organization, error, filter, onFilterChange, onRetry }) => {
	const statusFilterId = useId();

	if (!organization) {
		return (
			<>
				<title>{pageTitle("Provisioner jobs")}</title>

				<EmptyState message="Organization not found" />
			</>
		);
	}

	return (
		<div className="w-full max-w-(--breakpoint-2xl) pb-10">
			<title>
				{pageTitle(
					"Provisioner jobs",
					organization.display_name || organization.name,
				)}
			</title>

			<section>
				<SettingsHeader>
					<SettingsHeaderTitle>Provisioner jobs</SettingsHeaderTitle>
					<SettingsHeaderDescription>
						Provisioner jobs are the individual tasks assigned to provisioners
						when the workspaces are being built.{" "}
						<SettingsHeaderDocsLink
							href={docs("/admin/provisioners/manage-provisioner-jobs")}
						/>
					</SettingsHeaderDescription>
				</SettingsHeader>

				<div className="flex items-center gap-2">
					{filter.ids && (
						<div className="relative">
							<Badge className="h-10 text-sm pl-3 pr-10 font-mono">
								{filter.ids}
							</Badge>
							<div className="size-10 flex items-center justify-center absolute top-0 right-0">
								<Tooltip>
									<TooltipTrigger asChild>
										<Button
											size="icon"
											variant="subtle"
											onClick={() => {
												onFilterChange({ ...filter, ids: "" });
											}}
										>
											<span className="sr-only">Clear ID</span>
											<XIcon />
										</Button>
									</TooltipTrigger>
									<TooltipContent>Clear ID</TooltipContent>
								</Tooltip>
							</div>
						</div>
					)}

					<Select
						value={filter.status}
						onValueChange={(status) => {
							onFilterChange({
								...filter,
								status,
							});
						}}
					>
						<SelectTrigger
							// Radix's combobox trigger takes no name from its content. With
							// no status picked, only the label shows, but the name keeps the
							// value.
							aria-label={filter.status ? undefined : "Status: All"}
							aria-labelledby={
								filter.status
									? `${statusFilterId}-label ${statusFilterId}-value`
									: undefined
							}
							className="w-45 justify-start gap-1"
						>
							{filter.status ? (
								<>
									<span id={`${statusFilterId}-label`}>Status:</span>
									<span id={`${statusFilterId}-value`} className="mr-auto">
										<SelectValue />
									</span>
								</>
							) : (
								<span className="mr-auto">Status</span>
							)}
						</SelectTrigger>
						<SelectContent>
							<SelectGroup>
								{StatusFilters.map((status) => (
									<SelectItem key={status} value={status}>
										<StatusIndicator variant={variantByStatus[status]}>
											<StatusIndicatorDot />
											<span className="block first-letter:uppercase">
												{status}
											</span>
										</StatusIndicator>
									</SelectItem>
								))}
							</SelectGroup>
						</SelectContent>
					</Select>
				</div>

				<Table className="mt-6">
					<TableHeader>
						<TableRow>
							<TableHead>Created</TableHead>
							<TableHead>Type</TableHead>
							<TableHead>Template</TableHead>
							<TableHead>Tags</TableHead>
							<TableHead>Status</TableHead>
							<TableHead />
						</TableRow>
					</TableHeader>
					<TableBody>
						{jobs ? (
							jobs.length > 0 ? (
								jobs.map((j) => (
									<JobRow
										defaultIsOpen={filter.ids.includes(j.id)}
										key={j.id}
										job={j}
									/>
								))
							) : (
								<TableEmpty message="No provisioner jobs found" />
							)
						) : error ? (
							<TableEmpty
								message="Error loading the provisioner jobs"
								cta={
									<Button size="sm" onClick={onRetry}>
										Retry
									</Button>
								}
							/>
						) : (
							<TableLoader />
						)}
					</TableBody>
				</Table>
			</section>
		</div>
	);
};

export default OrganizationProvisionerJobsPageView;
