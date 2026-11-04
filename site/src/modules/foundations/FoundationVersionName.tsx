import { useQuery } from "react-query";
import { foundationVersion } from "#/api/queries/foundations";
import { Skeleton } from "#/components/Skeleton/Skeleton";

type FoundationVersionNameProps = {
	foundationId: string;
	/** Undefined when there is no version, for example before an Apply. */
	versionId: string | undefined;
};

/**
 * Shows the name of a foundation version, which foundations only reference by
 * ID.
 */
export const FoundationVersionName: React.FC<FoundationVersionNameProps> = ({
	foundationId,
	versionId,
}) => {
	const versionQuery = useQuery({
		...foundationVersion(foundationId, versionId ?? ""),
		enabled: Boolean(versionId),
	});

	if (!versionId) {
		return <span className="text-content-secondary">None</span>;
	}
	if (versionQuery.data) {
		return <span className="font-mono">{versionQuery.data.name}</span>;
	}
	if (versionQuery.isError) {
		return <span className="text-content-secondary">Unknown</span>;
	}
	return <Skeleton variant="text" className="inline-block w-24" />;
};
