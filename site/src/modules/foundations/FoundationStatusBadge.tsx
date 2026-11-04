import type { FoundationStatus } from "#/api/typesGenerated";
import { Badge, type BadgeProps } from "#/components/Badge/Badge";

const statusBadges: Record<
	FoundationStatus,
	{ label: string; variant: NonNullable<BadgeProps["variant"]> }
> = {
	never_applied: { label: "Never applied", variant: "default" },
	applied: { label: "Applied", variant: "green" },
	failed: { label: "Failed", variant: "warning" },
	destroyed: { label: "Destroyed", variant: "default" },
	needs_reconciliation: {
		label: "Needs reconciliation",
		variant: "destructive",
	},
};

type FoundationStatusBadgeProps = {
	status: FoundationStatus;
	size?: BadgeProps["size"];
};

/** Shows a foundation's status with a color for how much attention it needs. */
export const FoundationStatusBadge: React.FC<FoundationStatusBadgeProps> = ({
	status,
	size = "sm",
}) => {
	const { label, variant } = statusBadges[status];
	return (
		<Badge size={size} variant={variant}>
			{label}
		</Badge>
	);
};
