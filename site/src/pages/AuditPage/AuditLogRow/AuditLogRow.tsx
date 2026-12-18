import { cn } from "cn";
import { InfoIcon, NetworkIcon } from "lucide-react";
import { useState } from "react";
import { Link as RouterLink } from "react-router";
import userAgentParser from "ua-parser-js";
import type { AuditLog } from "#/api/typesGenerated";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Avatar } from "#/components/Avatar/Avatar";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import { Link } from "#/components/Link/Link";
import { StatusBadge } from "#/components/StatusBadge/StatusBadge";
import { TableCell } from "#/components/Table/Table";
import { TimelineEntry } from "#/components/Timeline/TimelineEntry";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { getBuildReasonLabel } from "#/utils/workspace";
import { AuditLogDescription } from "./AuditLogDescription/AuditLogDescription";
import { AuditLogDiff } from "./AuditLogDiff/AuditLogDiff";
import { determineGroupDiff } from "./AuditLogDiff/auditUtils";

type AuditLogRowProps = {
	auditLog: AuditLog;
	// Useful for Storybook
	defaultIsDiffOpen?: boolean;
	showOrgDetails: boolean;
};

export const AuditLogRow: React.FC<AuditLogRowProps> = ({
	auditLog,
	defaultIsDiffOpen = false,
	showOrgDetails,
}) => {
	const [isDiffOpen, setIsDiffOpen] = useState(defaultIsDiffOpen);
	const diffs = Object.entries(auditLog.diff);
	const shouldDisplayDiff = diffs.length > 0;
	const userAgent = auditLog.user_agent
		? userAgentParser(auditLog.user_agent)
		: undefined;

	let auditDiff = auditLog.diff;

	// groups have nested diffs (group members)
	if (auditLog.resource_type === "group") {
		auditDiff = determineGroupDiff(auditLog.diff);
	}

	const toggle = () => {
		if (shouldDisplayDiff) {
			setIsDiffOpen((v) => !v);
		}
	};

	return (
		<TimelineEntry
			key={auditLog.id}
			data-testid={`audit-log-row-${auditLog.id}`}
			clickable={shouldDisplayDiff}
		>
			<TableCell className="p-0! border-t text-base">
				<Collapsible open={isDiffOpen} onOpenChange={setIsDiffOpen}>
					{/* oxlint-disable-next-line jsx-a11y/click-events-have-key-events -- Clicking the row is a mouse shortcut; keyboard users use the disclosure button. */}
					<div
						className={cn(
							"flex flex-row items-center gap-4 py-4 px-8",
							shouldDisplayDiff && "relative cursor-pointer",
						)}
						onClick={toggle}
					>
						<div className="flex items-center gap-4 flex-1">
							<div className="flex items-center gap-4 w-full">
								{/*
								 * Session logs don't have an associated user to the log,
								 * so when it happens we display a default icon to represent non user actions
								 */}
								{auditLog.user ? (
									<Avatar
										fallback={auditLog.user.username}
										src={auditLog.user.avatar_url}
									/>
								) : (
									<Avatar>
										<NetworkIcon className="size-full p-1" />
									</Avatar>
								)}

								<div className="flex items-baseline justify-between w-full font-normal gap-4">
									<div className="flex items-baseline gap-2">
										<AuditLogDescription auditLog={auditLog} />
										{auditLog.is_deleted && (
											<span className="text-xs text-content-secondary">
												(deleted)
											</span>
										)}
										<span className="text-content-secondary text-xs">
											{new Date(auditLog.time).toLocaleTimeString()}
										</span>
									</div>

									<div className="flex items-center gap-4">
										<StatusBadge isHttpCode code={auditLog.status_code} />

										{/* With multi-org, there is not enough space so show
                      everything in a tooltip. */}
										{showOrgDetails ? (
											<Tooltip interactive>
												<TooltipTrigger aria-label="Request details">
													<InfoIcon className="size-icon-sm text-content-secondary" />
												</TooltipTrigger>
												<TooltipContent side="bottom">
													<div className="flex flex-col gap-2">
														{auditLog.ip && (
															<div>
																<h4 className="m-0 text-content-primary leading-[150%] font-semibold">
																	IP:
																</h4>
																<div>{auditLog.ip}</div>
															</div>
														)}
														{userAgent?.os.name && (
															<div>
																<h4 className="m-0 text-content-primary leading-[150%] font-semibold">
																	OS:
																</h4>
																<div>{userAgent.os.name}</div>
															</div>
														)}
														{userAgent?.browser.name && (
															<div>
																<h4 className="m-0 text-content-primary leading-[150%] font-semibold">
																	Browser:
																</h4>
																<div>
																	{userAgent.browser.name}{" "}
																	{userAgent.browser.version}
																</div>
															</div>
														)}
														{auditLog.organization && (
															<div>
																<h4 className="m-0 text-content-primary leading-[150%] font-semibold">
																	Organization:
																</h4>
																<Link
																	asChild
																	showExternalIcon={false}
																	className="px-0"
																>
																	<RouterLink
																		to={`/organizations/${auditLog.organization.name}`}
																	>
																		{auditLog.organization.display_name ||
																			auditLog.organization.name}
																	</RouterLink>
																</Link>
															</div>
														)}
														{auditLog.additional_fields?.build_reason &&
															auditLog.action === "start" && (
																<div>
																	<h4 className="m-0 text-content-primary leading-normal font-semibold">
																		Reason:
																	</h4>
																	<div>
																		{getBuildReasonLabel(
																			auditLog.additional_fields.build_reason,
																		)}
																	</div>
																</div>
															)}
														{auditLog.additional_fields?.api_key_id && (
															<div>
																<h4 className="m-0 text-content-primary leading-normal font-semibold">
																	API key:
																</h4>
																<div>
																	{auditLog.additional_fields.api_key_id}
																</div>
															</div>
														)}
													</div>
												</TooltipContent>
											</Tooltip>
										) : (
											<div className="flex items-baseline gap-2">
												{auditLog.ip && (
													<span className="text-xs text-content-secondary block">
														<span>IP: </span>
														<strong>{auditLog.ip}</strong>
													</span>
												)}
												{userAgent?.os.name && (
													<span className="text-xs text-content-secondary block">
														<span>OS: </span>
														<strong>{userAgent.os.name}</strong>
													</span>
												)}
												{userAgent?.browser.name && (
													<span className="text-xs text-content-secondary block">
														<span>Browser: </span>
														<strong>
															{userAgent.browser.name}{" "}
															{userAgent.browser.version}
														</strong>
													</span>
												)}
												{auditLog.additional_fields?.build_reason &&
													auditLog.action === "start" && (
														<span className="text-xs text-content-secondary block">
															<span>Reason: </span>
															<strong>
																{getBuildReasonLabel(
																	auditLog.additional_fields.build_reason,
																)}
															</strong>
														</span>
													)}
												{auditLog.additional_fields?.api_key_id && (
													<span className="text-xs text-content-secondary block">
														<span>API key: </span>
														<strong>
															{auditLog.additional_fields.api_key_id}
														</strong>
													</span>
												)}
											</div>
										)}
									</div>
								</div>
							</div>
						</div>

						{shouldDisplayDiff ? (
							<CollapsibleTrigger asChild>
								<button
									type="button"
									aria-label="View changes"
									// The row's own click handler would toggle a second time.
									onClick={(e) => e.stopPropagation()}
									className="size-6 flex items-center justify-center p-0 border-0 bg-transparent text-inherit rounded cursor-pointer focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
								>
									<ChevronDownIcon open={isDiffOpen} />
								</button>
							</CollapsibleTrigger>
						) : (
							<div className="ml-6" />
						)}
					</div>

					{shouldDisplayDiff && (
						<CollapsibleContent>
							<AuditLogDiff diff={auditDiff} />
						</CollapsibleContent>
					)}
				</Collapsible>
			</TableCell>
		</TimelineEntry>
	);
};
