import type { Foundation, FoundationVersion } from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";

type FoundationVersionLabelProps = {
	foundation: Foundation;
	version: FoundationVersion;
};

/**
 * Shows a version's name, marked when it is the foundation's latest version
 * or the version that produced its current infrastructure.
 */
export const FoundationVersionLabel: React.FC<FoundationVersionLabelProps> = ({
	foundation,
	version,
}) => {
	return (
		<div className="flex flex-wrap items-center gap-2">
			<span className="font-mono font-semibold">{version.name}</span>
			{version.id === foundation.latest_version_id && (
				<Badge size="sm" variant="info">
					Latest
				</Badge>
			)}
			{version.id === foundation.applied_version_id && (
				<Badge size="sm" variant="green">
					Applied
				</Badge>
			)}
		</div>
	);
};
