/**
 * @fileoverview TODO: centralize navigation code here! URL constants, URL formatting, all of it
 */

import { useCallback } from "react";
import type { DashboardValue } from "./dashboard/DashboardProvider";
import { useDashboard } from "./dashboard/useDashboard";

type LinkThunk = (state: DashboardValue) => string;

export function useLinks() {
	const dashboard = useDashboard();
	const get = useCallback(
		(thunk: LinkThunk): string => thunk(dashboard),
		[dashboard],
	);
	return get;
}

export const linkToTemplate =
	(organizationName: string, templateName: string): LinkThunk =>
	(dashboard) =>
		dashboard.showOrganizations
			? `/templates/${organizationName}/${templateName}`
			: `/templates/${templateName}`;

/** The URL of a foundation's Overview; its tabs are paths below it. */
export const linkToFoundation = (
	organizationName: string,
	foundationName: string,
): string => `/foundations/${organizationName}/${foundationName}`;

/**
 * The URL of a foundation's Builds tab.
 *
 * @param foundation Can be the foundation's name or ID
 */
export const linkToFoundationBuilds = (
	organizationName: string,
	foundation: string,
): string => `${linkToFoundation(organizationName, foundation)}/builds`;

/** The URL of the page of one of a foundation's builds. */
export const linkToFoundationBuild = (
	organizationName: string,
	foundationName: string,
	buildNumber: number,
): string =>
	`${linkToFoundationBuilds(organizationName, foundationName)}/${buildNumber}`;
