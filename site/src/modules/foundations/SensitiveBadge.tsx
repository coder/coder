import { LockIcon } from "lucide-react";
import { Badge } from "#/components/Badge/Badge";

/** Stands in for the value of a sensitive output. */
export const SensitiveBadge: React.FC = () => {
	return (
		<Badge>
			<LockIcon aria-hidden="true" />
			Sensitive
		</Badge>
	);
};
