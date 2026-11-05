import { cn } from "cn";
import { ChevronRightIcon, TriangleAlertIcon } from "lucide-react";
import { useState } from "react";
import { Link as RouterLink } from "react-router";
import type { ProvisionerJob } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { TableCell, TableRow } from "#/components/Table/Table";
import { linkToFoundation } from "#/modules/navigation";
import { JobStatusIndicator } from "#/modules/provisioners/JobStatusIndicator";
import {
	ProvisionerTag,
	ProvisionerTags,
	ProvisionerTruncateTags,
} from "#/modules/provisioners/ProvisionerTags";
import { relativeTime } from "#/utils/time";
import { CancelJobButton } from "./CancelJobButton";

type JobRowProps = {
	job: ProvisionerJob;
	organizationName: string;
	defaultIsOpen: boolean;
};

export const JobRow: React.FC<JobRowProps> = ({
	job,
	organizationName,
	defaultIsOpen = false,
}) => {
	const metadata = job.metadata;
	const [isOpen, setIsOpen] = useState(defaultIsOpen);
	const queue = {
		size: job.queue_size,
		position: job.queue_position,
	};

	return (
		<>
			<TableRow key={job.id}>
				<TableCell>
					<Button
						variant="subtle"
						size="sm"
						className={cn([
							isOpen && "text-content-primary",
							"p-0 h-auto min-w-0 align-middle",
						])}
						onClick={() => {
							setIsOpen((v) => !v);
						}}
					>
						<ChevronRightIcon
							className={cn("mr-4 transition-transform", isOpen && "rotate-90")}
						/>
						<span className="sr-only">({isOpen ? "Hide" : "Show more"})</span>
						<span className="block first-letter:uppercase">
							{relativeTime(new Date(job.created_at))}
						</span>
					</Button>
				</TableCell>
				<TableCell>
					<Badge>{job.type}</Badge>
				</TableCell>
				<TableCell>
					<JobSource job={job} organizationName={organizationName} />
				</TableCell>
				<TableCell>
					<ProvisionerTruncateTags tags={job.tags} />
				</TableCell>
				<TableCell>
					<JobStatusIndicator status={job.status} queue={queue} />
				</TableCell>
				<TableCell className="text-right">
					<CancelJobButton job={job} />
				</TableCell>
			</TableRow>

			{isOpen && (
				<TableRow>
					<TableCell colSpan={999} className="p-4 border-t-0">
						{job.status === "failed" && (
							<div
								className={cn([
									"inline-flex items-center gap-2 rounded border border-solid border-border p-2",
									"text-content-primary bg-surface-secondary mb-4",
								])}
							>
								<TriangleAlertIcon className="text-content-destructive size-icon-sm p-0.5" />
								<span className="[&:first-letter]:uppercase">{job.error}</span>
							</div>
						)}
						<dl
							className={cn([
								"text-xs text-content-secondary",
								"m-0 grid grid-cols-[auto_1fr] gap-x-4 items-center",
								"[&_dd]:text-content-primary [&_dd]:font-mono [&_dd]:leading-[22px] [&_dt]:font-medium",
							])}
						>
							<dt>Job ID:</dt>
							<dd>{job.id}</dd>

							<dt>Available provisioners:</dt>
							<dd>
								{job.available_workers
									? JSON.stringify(job.available_workers)
									: "[]"}
							</dd>

							{job.worker_id && (
								<>
									<dt>Completed by provisioner:</dt>
									<dd className="flex items-center gap-2">
										<span>{job.worker_name || "[removed]"}</span>
										{job.worker_name && (
											<Button size="xs" variant="outline" asChild>
												<RouterLink
													to={`../provisioners?${new URLSearchParams({ ids: job.worker_id })}`}
												>
													View provisioner
												</RouterLink>
											</Button>
										)}
									</dd>
								</>
							)}

							{job.type === "foundation_build" ? (
								<>
									<dt>Foundation:</dt>
									<dd>{metadata.foundation_name || "Unknown"}</dd>
								</>
							) : (
								<>
									<dt>Associated workspace:</dt>
									<dd>{metadata.workspace_name ?? "null"}</dd>
								</>
							)}

							<dt>Creation time:</dt>
							<dd data-pixel="ignore">{job.created_at}</dd>

							{job.queue_position > 0 && (
								<>
									<dt>Queue:</dt>
									<dd>
										{job.queue_position}/{job.queue_size}
									</dd>
								</>
							)}

							<dt>Tags:</dt>
							<dd>
								<ProvisionerTags>
									{Object.entries(job.tags).map(([key, value]) => (
										<ProvisionerTag key={key} label={key} value={value} />
									))}
								</ProvisionerTags>
							</dd>
						</dl>
					</TableCell>
				</TableRow>
			)}
		</>
	);
};

type JobSourceProps = {
	job: ProvisionerJob;
	organizationName: string;
};

const JobSource: React.FC<JobSourceProps> = ({ job, organizationName }) => {
	const { metadata } = job;
	if (job.type === "foundation_build" && metadata.foundation_name) {
		return (
			<div className="flex items-center gap-1 whitespace-nowrap">
				<span>Foundation:</span>
				<Link asChild size="sm" showExternalIcon={false} className="pl-0">
					<RouterLink
						to={linkToFoundation(organizationName, metadata.foundation_name)}
					>
						{metadata.foundation_name}
					</RouterLink>
				</Link>
			</div>
		);
	}
	if (metadata.template_name === "") {
		return <span>-</span>;
	}
	return (
		<div className="flex items-center gap-1 whitespace-nowrap">
			<Avatar
				variant="icon"
				src={metadata.template_icon}
				fallback={metadata.template_display_name || metadata.template_name}
			/>
			{metadata.template_display_name || metadata.template_name}
		</div>
	);
};
