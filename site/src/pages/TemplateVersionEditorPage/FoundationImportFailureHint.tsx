import { Link as RouterLink } from "react-router";
import type { Foundation } from "#/api/typesGenerated";
import { Link } from "#/components/Link/Link";
import { linkToFoundation } from "#/modules/navigation";
import {
	type AlertVariant,
	VariantAlert,
} from "#/modules/provisioners/ProvisionerAlert";

type FoundationImportFailureHintProps = {
	/** The foundation the template is attached to now. */
	foundation: Foundation;
	/** The output snapshot the failed import received, if it received one. */
	importSnapshotId: string | undefined;
	organizationName: string;
	variant: AlertVariant;
};

/** Suggests how a failed import may involve the template's foundation outputs. */
export const FoundationImportFailureHint: React.FC<
	FoundationImportFailureHintProps
> = ({ foundation, importSnapshotId, organizationName, variant }) => {
	const name = foundation.display_name || foundation.name;
	const foundationLink = (
		<Link asChild showExternalIcon={false}>
			<RouterLink to={linkToFoundation(organizationName, foundation.name)}>
				{name}
			</RouterLink>
		</Link>
	);

	let message: React.ReactNode;
	if (!foundation.output_snapshot_id) {
		message = (
			<>
				{foundationLink} has no outputs yet. Apply it, then build this version
				again.
			</>
		);
	} else if (!importSnapshotId) {
		message = (
			<>
				This version received no outputs from {foundationLink} when it was
				imported. Build it again to import it with {name}&apos;s current
				outputs.
			</>
		);
	} else {
		message = (
			<>
				This template reads outputs from {foundationLink}. If the error involves
				them, update the template to match the outputs {name} publishes, or
				apply {name} so it publishes the outputs the template expects.
			</>
		);
	}

	return (
		<VariantAlert severity="info" variant={variant}>
			{message}
		</VariantAlert>
	);
};
