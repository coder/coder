import { useQuery } from "react-query";
import { templateVersionDocuments } from "#/api/queries/templates";
import { useTemplateLayoutContext } from "#/pages/TemplatePage/TemplateLayout";
import { pageTitle } from "#/utils/page";
import { TemplateDocsPageView } from "./TemplateDocsPageView";

export default function TemplateDocsPage() {
	const { template, activeVersion } = useTemplateLayoutContext();
	const docs = useQuery(
		templateVersionDocuments(template.organization_id, activeVersion.id),
	);

	return (
		<>
			<title>{pageTitle(template.name, "Documentation")}</title>
			<TemplateDocsPageView
				key={activeVersion.id}
				readme={activeVersion.readme}
				documents={docs.data ?? []}
				isLoading={docs.isLoading}
				error={docs.error}
			/>
		</>
	);
}
