import { useQuery } from "react-query";
import { templateFiles } from "#/api/queries/templates";
import type { FoundationVersion } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { TemplateFiles } from "#/modules/templates/TemplateFiles/TemplateFiles";

type FoundationVersionFilesProps = {
	version: FoundationVersion;
};

/** Shows the files of a foundation version, read only. */
export const FoundationVersionFiles: React.FC<FoundationVersionFilesProps> = ({
	version,
}) => {
	const filesQuery = useQuery(templateFiles(version.file_id));

	if (!filesQuery.data) {
		return filesQuery.error ? (
			<ErrorAlert error={filesQuery.error} />
		) : (
			<Loader />
		);
	}
	return (
		<div className="flex flex-col gap-6">
			{Boolean(filesQuery.error) && <ErrorAlert error={filesQuery.error} />}
			<TemplateFiles currentFiles={filesQuery.data} />
		</div>
	);
};
