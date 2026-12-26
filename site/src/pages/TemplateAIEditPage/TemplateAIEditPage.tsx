import { useMutation, useQuery, useQueryClient } from "react-query";
import { useParams, useSearchParams } from "react-router";
import { createChat } from "#/api/queries/chats";
import {
	templateByName,
	templateFiles,
	templateVersion,
} from "#/api/queries/templates";
import type { Template } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import { TemplateAIEditPageView } from "./TemplateAIEditPageView";
import { NO_CHECK_PROGRESS } from "./templateSession";
import { useSessionActions, useSessionState } from "./useTemplateSession";

const CHAT_PARAM = "chat";

type SessionProps = {
	template: Template;
	templateLink: string;
};

const TemplateAIEditPage: React.FC = () => {
	const { organization = "default", template: templateName } = useParams() as {
		organization?: string;
		template: string;
	};
	const [searchParams] = useSearchParams();
	const chatId = searchParams.get(CHAT_PARAM);
	const templateQuery = useQuery(templateByName(organization, templateName));
	const getLink = useLinks();

	if (templateQuery.error) {
		return (
			<div className="p-4">
				<ErrorAlert error={templateQuery.error} />
			</div>
		);
	}
	if (!templateQuery.data) {
		return <Loader />;
	}
	const template = templateQuery.data;
	const templateLink = getLink(
		linkToTemplate(template.organization_name, template.name),
	);
	return chatId ? (
		<TemplateSession
			template={template}
			templateLink={templateLink}
			chatId={chatId}
		/>
	) : (
		<NewTemplateSession template={template} templateLink={templateLink} />
	);
};

const NewTemplateSession: React.FC<SessionProps> = ({
	template,
	templateLink,
}) => {
	const queryClient = useQueryClient();
	const [, setSearchParams] = useSearchParams();
	const createMutation = useMutation(createChat(queryClient));
	// A session opens from the template's active version, so those are the
	// files to show before the first prompt creates the session.
	const versionQuery = useQuery(templateVersion(template.active_version_id));
	const fileId = versionQuery.data?.job.file_id;
	const filesQuery = useQuery({
		...templateFiles(fileId ?? ""),
		enabled: fileId !== undefined,
	});

	return (
		<TemplateAIEditPageView
			templateName={template.display_name || template.name}
			templateLink={templateLink}
			isLoading={false}
			loadError={versionQuery.error ?? filesQuery.error ?? undefined}
			isUnavailable={false}
			transcript={[]}
			hasOlderMessages={false}
			isBusy={false}
			checkProgress={NO_CHECK_PROGRESS}
			chatError={undefined}
			files={filesQuery.data ?? {}}
			proposal={[]}
			proposalCheck={undefined}
			isSending={createMutation.isPending}
			isResolving={false}
			actionError={createMutation.error}
			onSend={(text, sent) =>
				createMutation.mutate(
					{
						organization_id: template.organization_id,
						template_id: template.id,
						content: [{ type: "text", text }],
					},
					{
						onSuccess: (created) => {
							sent();
							setSearchParams({ [CHAT_PARAM]: created.id }, { replace: true });
						},
					},
				)
			}
			onAccept={() => {}}
			onReject={() => {}}
		/>
	);
};

type TemplateSessionProps = SessionProps & {
	chatId: string;
};

const TemplateSession: React.FC<TemplateSessionProps> = ({
	template,
	templateLink,
	chatId,
}) => {
	const state = useSessionState(chatId);
	const actions = useSessionActions(chatId);

	return (
		<TemplateAIEditPageView
			templateName={template.display_name || template.name}
			templateLink={templateLink}
			{...state}
			{...actions}
		/>
	);
};

export default TemplateAIEditPage;
