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

/**
 * Foundation routes only exist as /foundations/:organization/:foundation, so
 * unlike template links these ignore showOrganizations.
 */
export const linkToFoundation = (
	organizationName: string,
	foundationName: string,
): string => `/foundations/${organizationName}/${foundationName}`;

/** Links to a foundation build's page, which the URL addresses by number. */
export const linkToFoundationBuild = (
	organizationName: string,
	foundationName: string,
	buildNumber: number,
): string =>
	`${linkToFoundation(organizationName, foundationName)}/builds/${buildNumber}`;
