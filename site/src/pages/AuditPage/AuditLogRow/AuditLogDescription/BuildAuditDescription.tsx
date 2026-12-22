import { useMemo } from "react";
import { Link as RouterLink } from "react-router";
import type { AuditLog } from "#/api/typesGenerated";
import { Link } from "#/components/Link/Link";
import {
	legacySystemBuildReasons,
	systemBuildReasons,
} from "#/utils/workspace";

type BuildAuditDescriptionProps = {
	auditLog: AuditLog;
};

export const BuildAuditDescription: React.FC<BuildAuditDescriptionProps> = ({
	auditLog,
}) => {
	const workspaceName = auditLog.additional_fields?.workspace_name?.trim();
	// workspaces can be started/stopped/deleted by a user, or kicked off automatically by Coder
	const buildReason = auditLog.additional_fields?.build_reason;
	// A cancel is always requested by a user, even when the canceled build was automatic.
	const isCancel = auditLog.action === "cancel";
	const user =
		!isCancel &&
		buildReason &&
		(systemBuildReasons.includes(buildReason) ||
			legacySystemBuildReasons.includes(buildReason))
			? "Coder automatically"
			: auditLog.user
				? auditLog.user.username.trim()
				: "Unauthenticated user";

	const action = useMemo(() => {
		switch (auditLog.action) {
			case "start":
				return "started";
			case "stop":
				return "stopped";
			case "delete":
				return "deleted";
			case "cancel":
				return "canceled";
			default:
				return auditLog.action;
		}
	}, [auditLog.action]);

	return (
		<span>
			{user} <strong>{action}</strong> {isCancel && "build for "}workspace{" "}
			{auditLog.resource_link ? (
				<Link asChild showExternalIcon={false} className="text-base px-0">
					<RouterLink to={auditLog.resource_link}>
						<strong>{workspaceName}</strong>
					</RouterLink>
				</Link>
			) : (
				<strong>{workspaceName}</strong>
			)}
		</span>
	);
};
