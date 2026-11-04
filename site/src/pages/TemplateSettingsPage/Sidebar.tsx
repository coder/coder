import {
	Sidebar as BaseSidebar,
	SettingsSidebarNavItem,
} from "#/components/Sidebar/Sidebar";
import { useDashboard } from "#/modules/dashboard/useDashboard";

export const Sidebar: React.FC = () => {
	const { experiments } = useDashboard();

	return (
		<BaseSidebar>
			<div className="flex flex-col gap-1">
				<SettingsSidebarNavItem end href="">
					General
				</SettingsSidebarNavItem>
				<SettingsSidebarNavItem href="permissions">
					Permissions
				</SettingsSidebarNavItem>
				<SettingsSidebarNavItem href="variables">
					Variables
				</SettingsSidebarNavItem>
				<SettingsSidebarNavItem href="parameters">
					Parameters
				</SettingsSidebarNavItem>
				<SettingsSidebarNavItem href="schedule">
					Schedule
				</SettingsSidebarNavItem>
				{experiments.includes("foundations") && (
					<SettingsSidebarNavItem href="foundation">
						Foundation
					</SettingsSidebarNavItem>
				)}
			</div>
		</BaseSidebar>
	);
};
