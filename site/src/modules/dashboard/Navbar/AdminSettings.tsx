import { cn } from "cn";
import { Link } from "react-router";
import { DropdownMenuItem } from "#/components/DropdownMenu/DropdownMenu";

/**
 * Permissions that determine which items appear in the Admin settings menu.
 * Shared by the desktop `DeploymentDropdown` and mobile `SectionSwitcher` so
 * both surfaces render the same set of items from a single source of truth.
 */
type AdminSettingsItemsProps = {
	itemClassName?: string;
	activePathname?: string;
	permissions: AdminSettingsPermissions;
};

export type AdminSettingsPermissions = {
	canViewDeployment?: boolean;
	canViewOrganizations?: boolean;
	canViewAISettings?: boolean;
	canViewAuditLog?: boolean;
	canViewConnectionLog?: boolean;
	canViewAIBridge?: boolean;
	canViewHealth?: boolean;
};

/**
 * Builds the ordered list of Admin settings menu items for the given
 * permissions. Organizations is always available; the rest are gated behind
 * their respective permissions.
 */
export const AdminSettingsItems: React.FC<AdminSettingsItemsProps> = ({
	itemClassName,
	activePathname,
	permissions,
}) => {
	return (
		<>
			{permissions.canViewDeployment && (
				<AdminSettingsItem
					to="/deployment"
					itemClassName={itemClassName}
					activePathname={activePathname}
				>
					Deployment
				</AdminSettingsItem>
			)}
			{permissions.canViewOrganizations && (
				<AdminSettingsItem
					to="/organizations"
					itemClassName={itemClassName}
					activePathname={activePathname}
				>
					Organizations
				</AdminSettingsItem>
			)}
			{permissions.canViewAISettings && (
				<AdminSettingsItem
					to="/ai/settings"
					itemClassName={itemClassName}
					activePathname={activePathname}
				>
					AI
				</AdminSettingsItem>
			)}
			{permissions.canViewAuditLog && (
				<AdminSettingsItem
					to="/audit"
					itemClassName={itemClassName}
					activePathname={activePathname}
				>
					Audit logs
				</AdminSettingsItem>
			)}
			{permissions.canViewConnectionLog && (
				<AdminSettingsItem
					to="/connectionlog"
					itemClassName={itemClassName}
					activePathname={activePathname}
				>
					Connection logs
				</AdminSettingsItem>
			)}
			{permissions.canViewAIBridge && (
				<AdminSettingsItem
					to="/ai-gateway/sessions"
					itemClassName={itemClassName}
					activePathname={activePathname}
				>
					AI sessions
				</AdminSettingsItem>
			)}
			{permissions.canViewHealth && (
				<AdminSettingsItem
					to="/health"
					itemClassName={itemClassName}
					activePathname={activePathname}
				>
					Healthcheck
				</AdminSettingsItem>
			)}
		</>
	);
};

type AdminSettingsItemProps = {
	to: string;
	itemClassName?: string;
	activePathname?: string;
	children: React.ReactNode;
};

const AdminSettingsItem: React.FC<AdminSettingsItemProps> = ({
	to,
	itemClassName,
	activePathname,
	children,
}) => {
	const active =
		activePathname === to || activePathname?.startsWith(`${to}/`) === true;
	return (
		<DropdownMenuItem
			asChild
			className={cn(
				itemClassName,
				active &&
					"border-l-2 border-content-primary pl-1.5 font-semibold text-content-primary",
			)}
		>
			<Link to={to} aria-current={active ? "page" : undefined}>
				{children}
			</Link>
		</DropdownMenuItem>
	);
};

/**
 * Whether the user has any permission that should surface the Admin settings
 * menu. Organizations alone does not gate visibility, matching prior behavior.
 */
export const canViewAdminSettings = (
	permissions: AdminSettingsPermissions,
): boolean => Object.values(permissions).some((canView) => canView);
