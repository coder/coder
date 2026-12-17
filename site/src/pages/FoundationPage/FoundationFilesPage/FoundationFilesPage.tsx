import { useInfiniteQuery, useQuery } from "react-query";
import { useSearchParams } from "react-router";
import {
	foundationVersion,
	foundationVersions,
} from "#/api/queries/foundations";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { Loader } from "#/components/Loader/Loader";
import { FoundationVersionFiles } from "#/modules/foundations/FoundationVersionFiles";
import { selectedFoundationVersionNameOrId } from "#/modules/foundations/foundationVersions";
import { useFoundationLayoutContext } from "#/pages/FoundationPage/FoundationLayout";
import { pageTitle } from "#/utils/page";
import { FoundationVersionSelect } from "./FoundationVersionSelect";

/** The Files tab: a version's files, read only. */
const FoundationFilesPage: React.FC = () => {
	const { foundation, organizationName, foundationName } =
		useFoundationLayoutContext();
	const [searchParams, setSearchParams] = useSearchParams();
	const selectedVersion = selectedFoundationVersionNameOrId(
		foundation,
		searchParams.get("version"),
	);
	const versionQuery = useQuery({
		...foundationVersion(
			organizationName,
			foundationName,
			selectedVersion ?? "",
		),
		enabled: Boolean(selectedVersion),
	});
	// The picker lists the versions; their read error shows above the toolbar.
	const versionsQuery = useInfiniteQuery({
		...foundationVersions(organizationName, foundationName),
		enabled: Boolean(selectedVersion),
	});

	let content: React.ReactNode;
	if (!selectedVersion) {
		content = <EmptyState message="This foundation has no version yet." />;
	} else if (!versionQuery.data) {
		content = versionQuery.error ? (
			<ErrorAlert error={versionQuery.error} />
		) : (
			<Loader />
		);
	} else {
		const error = versionQuery.error ?? versionsQuery.error;
		content = (
			<div className="flex flex-col gap-6">
				{Boolean(error) && <ErrorAlert error={error} />}
				<div className="flex items-center gap-2">
					<FoundationVersionSelect
						organizationName={organizationName}
						foundationName={foundationName}
						selected={versionQuery.data}
						disabled={false}
						onSelect={(version) => setSearchParams({ version })}
					/>
				</div>
				<FoundationVersionFiles version={versionQuery.data} />
			</div>
		);
	}

	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Files")}
			</title>
			{content}
		</>
	);
};

export default FoundationFilesPage;
