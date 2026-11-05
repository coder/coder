import { Link as RouterLink } from "react-router";
import type {
	FoundationOutputReference,
	TemplateFoundationSwitchImpact,
} from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { Link } from "#/components/Link/Link";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { AdvisoryErrorAlert } from "./AdvisoryErrorAlert";

type SwitchReferenceScanProps = {
	templateLink: string;
	activeVersionId: string;
	targetName: string;
	impact: TemplateFoundationSwitchImpact | undefined;
	impactError: unknown;
	/**
	 * The names of the template's versions keyed by ID. Undefined while they
	 * load or when they failed to load.
	 */
	versionNames: ReadonlyMap<string, string> | undefined;
	versionsError: unknown;
};

/**
 * Shows the outputs the target lacks or publishes with a different type or
 * sensitivity, and the template versions in use that reference them.
 */
export const SwitchReferenceScan: React.FC<SwitchReferenceScanProps> = ({
	templateLink,
	activeVersionId,
	targetName,
	impact,
	impactError,
	versionNames,
	versionsError,
}) => {
	// A failed refetch keeps the previous scan on screen below the error.
	const impactErrorAlert = Boolean(impactError) && (
		<AdvisoryErrorAlert
			title="Could not scan the template versions in use"
			error={impactError}
		>
			You can still switch, but check which outputs the versions in use
			reference first.
		</AdvisoryErrorAlert>
	);
	if (!impact) {
		return impactErrorAlert || <ScanLoading />;
	}

	const hasReferences = impact.references.length > 0;
	if (hasReferences && !versionNames && !versionsError) {
		return <ScanLoading />;
	}

	return (
		<>
			{impactErrorAlert}
			{impact.breaking_outputs.length > 0 && (
				<p className="m-0 text-content-secondary">
					{targetName} lacks these outputs or publishes them with a different
					type or sensitivity:{" "}
					<span className="font-mono text-content-primary wrap-anywhere">
						{impact.breaking_outputs.join(", ")}
					</span>
				</p>
			)}
			{!hasReferences && (
				<p className="m-0 text-content-secondary">
					No template version in use references an output that {targetName}
					lacks or publishes with a different type or sensitivity.
				</p>
			)}
			{impact.references.some((reference) => !reference.resolved) && (
				<p className="m-0 text-content-secondary">
					Coder could not tell which outputs some versions use, for example
					through modules or dynamic indexing. Check them before you switch.
				</p>
			)}
			{Boolean(versionsError) && (
				<AdvisoryErrorAlert
					title="Could not load the template's version names"
					error={versionsError}
				>
					Each version below shows as Unknown version.
				</AdvisoryErrorAlert>
			)}
			{hasReferences && (
				<Table aria-label="Template versions that use incompatible outputs">
					<TableHeader>
						<TableRow>
							<TableHead className="w-1/3">Version</TableHead>
							<TableHead>Outputs it uses</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{impact.references.map((reference) => (
							<TableRow key={reference.template_version_id}>
								<TableCell>
									<VersionName
										name={versionNames?.get(reference.template_version_id)}
										templateLink={templateLink}
										isActive={reference.template_version_id === activeVersionId}
									/>
								</TableCell>
								<TableCell>
									<ReferencedOutputs reference={reference} />
								</TableCell>
							</TableRow>
						))}
					</TableBody>
				</Table>
			)}
		</>
	);
};

const ScanLoading: React.FC = () => {
	return (
		<p
			role="status"
			className="m-0 flex items-center gap-2 text-content-secondary"
		>
			<Spinner size="sm" loading />
			Scanning the template versions in use&hellip;
		</p>
	);
};

type VersionNameProps = {
	/**
	 * Undefined when the version names failed to load or do not include this
	 * version.
	 */
	name: string | undefined;
	templateLink: string;
	isActive: boolean;
};

const VersionName: React.FC<VersionNameProps> = ({
	name,
	templateLink,
	isActive,
}) => {
	return (
		<span className="flex flex-wrap items-center gap-2">
			{name ? (
				<Link asChild size="sm" showExternalIcon={false} className="pl-0">
					<RouterLink
						to={`${templateLink}/versions/${encodeURIComponent(name)}`}
					>
						{name}
					</RouterLink>
				</Link>
			) : (
				<span className="text-content-secondary">Unknown version</span>
			)}
			{isActive && (
				<Badge size="sm" variant="green">
					Active
				</Badge>
			)}
		</span>
	);
};

type ReferencedOutputsProps = {
	reference: FoundationOutputReference;
};

const ReferencedOutputs: React.FC<ReferencedOutputsProps> = ({ reference }) => {
	const names = reference.output_names;
	return (
		<span className="flex flex-col gap-1">
			{names.length > 0 && (
				<span className="font-mono wrap-anywhere">{names.join(", ")}</span>
			)}
			{!reference.resolved && (
				<span className="text-content-secondary">
					{names.length > 0
						? "Could not tell which other outputs it uses"
						: "Could not tell which outputs it uses"}
				</span>
			)}
		</span>
	);
};
