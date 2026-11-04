import { mutationOptions, type QueryClient } from "react-query";
import {
	attachTemplateFoundation,
	detachTemplateFoundation,
} from "#/api/queries/foundations";
import { templateByNameKey } from "#/api/queries/templates";
import type { Template } from "#/api/typesGenerated";

/**
 * The settings layout fetches the template by the organization segment of the
 * URL, which is "default" when the URL omits it, so the template the server
 * returns does not name the layout's query.
 */
const refreshSettingsTemplate = (
	queryClient: QueryClient,
	organizationName: string,
	template: Template,
) =>
	queryClient.invalidateQueries({
		queryKey: templateByNameKey(organizationName, template.name),
	});

/**
 * Attaches or switches the template on the template settings page.
 *
 * @param organizationName The organization segment of the settings URL.
 */
export const attachSettingsTemplateFoundation = (
	queryClient: QueryClient,
	organizationName: string,
) => {
	const options = attachTemplateFoundation(queryClient);
	return mutationOptions({
		...options,
		onSuccess: (template, variables, context) =>
			Promise.all([
				options.onSuccess?.(template, variables, context),
				refreshSettingsTemplate(queryClient, organizationName, template),
			]),
	});
};

/**
 * Detaches the template on the template settings page.
 *
 * @param organizationName The organization segment of the settings URL.
 */
export const detachSettingsTemplateFoundation = (
	queryClient: QueryClient,
	organizationName: string,
) => {
	const options = detachTemplateFoundation(queryClient);
	return mutationOptions({
		...options,
		onSuccess: (template, templateId, context) =>
			Promise.all([
				options.onSuccess?.(template, templateId, context),
				refreshSettingsTemplate(queryClient, organizationName, template),
			]),
	});
};
