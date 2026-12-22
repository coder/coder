import type { ChatModel } from "#/api/typesGenerated";
import type { ConfigurationEditing } from "./configurationRequests";

/**
 * A blocked action stays in the menu, greyed out, with a hint that says why.
 */
export type ConfigurationAction =
	| { kind: "toggle"; blocked: boolean }
	| { kind: "setDefault"; blocked: boolean }
	| { kind: "duplicate" }
	| { kind: "managePermissions" }
	| { kind: "delete"; blocked: boolean };

type ConfigurationActionOptions = {
	/** The provider is deleted or the model is retired. Only Delete stays. */
	modelUnavailable: boolean;
	hasDuplicateHandler: boolean;
	hasManagePermissionsHandler: boolean;
};

/**
 * The actions a saved configuration's menu offers, in menu order.
 *
 * The API accepts disabling or deleting the default, but chats that don't
 * pick a model would then fail or move to a default the admin didn't choose.
 * Both are blocked until another configuration is the default, and a disabled
 * configuration can't become the default. Without the current default, Set
 * as default couldn't ask before replacing it, so it's blocked too.
 */
export const configurationActions = (
	configuration: ChatModel,
	editing: ConfigurationEditing,
	options: ConfigurationActionOptions,
): ConfigurationAction[] => {
	const available = !options.modelUnavailable;
	const isDefault = configuration.is_default;
	const actions: ConfigurationAction[] = [];
	if (editing.canUpdate && available) {
		actions.push({
			kind: "toggle",
			blocked: isDefault && configuration.enabled,
		});
		if (!isDefault && configuration.enabled) {
			actions.push({
				kind: "setDefault",
				blocked: !editing.organizationDefaultLoaded,
			});
		}
	}
	if (editing.canCreate && available && options.hasDuplicateHandler) {
		actions.push({ kind: "duplicate" });
	}
	if (editing.canShare && available && options.hasManagePermissionsHandler) {
		actions.push({ kind: "managePermissions" });
	}
	if (editing.canDelete) {
		actions.push({ kind: "delete", blocked: isDefault });
	}
	return actions;
};
