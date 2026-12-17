import type { FoundationStatus } from "#/api/typesGenerated";
import { Badge, type BadgeProps } from "#/components/Badge/Badge";

const statusBadges: Record<
	FoundationStatus,
	{ label: string; variant: BadgeProps["variant"] }
> = {
	applied: { label: "Applied", variant: "green" },
	failed: { label: "Failed", variant: "destructive" },
	destroyed: { label: "Destroyed", variant: "default" },
	never_applied: { label: "Never applied", variant: "default" },
};

type FoundationStatusBadgeProps = {
	status: FoundationStatus;
};

/** The badge of a foundation's status. */
export const FoundationStatusBadge: React.FC<FoundationStatusBadgeProps> = ({
	status,
}) => {
	const { label, variant } = statusBadges[status];
	return <Badge variant={variant}>{label}</Badge>;
};
