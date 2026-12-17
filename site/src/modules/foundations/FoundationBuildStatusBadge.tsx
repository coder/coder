import type { ProvisionerJobStatus } from "#/api/typesGenerated";
import { Badge, type BadgeProps } from "#/components/Badge/Badge";

const statusBadges: Record<
	ProvisionerJobStatus,
	{ label: string; variant: BadgeProps["variant"] }
> = {
	succeeded: { label: "Succeeded", variant: "green" },
	failed: { label: "Failed", variant: "destructive" },
	canceled: { label: "Canceled", variant: "default" },
	pending: { label: "Pending", variant: "default" },
	running: { label: "Running", variant: "info" },
	canceling: { label: "Canceling", variant: "warning" },
	unknown: { label: "Unknown", variant: "default" },
};

type FoundationBuildStatusBadgeProps = {
	status: ProvisionerJobStatus;
};

/** The status of a foundation build's job. */
export const FoundationBuildStatusBadge: React.FC<
	FoundationBuildStatusBadgeProps
> = ({ status }) => {
	const { label, variant } = statusBadges[status];
	return <Badge variant={variant}>{label}</Badge>;
};
