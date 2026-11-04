import type { Foundation } from "#/api/typesGenerated";

/**
 * Returns the `coder exp foundations` command that runs `subcommand` on the
 * foundation. The organization flag is added when the deployment shows
 * organizations, since the CLI otherwise uses the default organization.
 */
export const getFoundationCLICommand = (
	subcommand: "push" | "reconcile",
	foundation: Foundation,
	organizationName: string,
	showOrganizations: boolean,
): string => {
	const command = `coder exp foundations ${subcommand} ${foundation.name}`;
	return showOrganizations ? `${command} --org ${organizationName}` : command;
};
