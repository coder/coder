import { useTemplateLayoutContext } from "#/pages/TemplatePage/TemplateLayout";
import { pageTitle } from "#/utils/page";
import { TemplateDocsPageView } from "./TemplateDocsPageView";

export default function TemplateDocsPage() {
	const { template, activeVersion } = useTemplateLayoutContext();

	return (
		<>
			<title>{pageTitle(template.name, "Documentation")}</title>
			<TemplateDocsPageView readme={activeVersion.readme} />
		</>
	);
}
