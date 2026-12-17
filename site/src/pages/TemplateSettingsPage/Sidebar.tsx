import {
	Sidebar as BaseSidebar,
	SettingsSidebarNavItem,
} from "#/components/Sidebar/Sidebar";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { isFoundationsExperimentOn } from "#/modules/permissions/foundations";

export const Sidebar: React.FC<{ canUpdateTemplate: boolean }> = ({
	canUpdateTemplate,
}) => {
	const { experiments } = useDashboard();

	return (
		<BaseSidebar>
			<div className="flex flex-col gap-1">
				{canUpdateTemplate && (
					<>
						<SettingsSidebarNavItem end href="">
							General
						</SettingsSidebarNavItem>
						<SettingsSidebarNavItem href="permissions">
							Permissions
						</SettingsSidebarNavItem>
						<SettingsSidebarNavItem href="variables">
							Variables
						</SettingsSidebarNavItem>
					</>
				)}
				<SettingsSidebarNavItem href="parameters">
					Parameters
				</SettingsSidebarNavItem>
				{canUpdateTemplate && (
					<SettingsSidebarNavItem href="schedule">
						Schedule
					</SettingsSidebarNavItem>
				)}
				{canUpdateTemplate && isFoundationsExperimentOn(experiments) && (
					<SettingsSidebarNavItem href="foundation">
						Foundation
					</SettingsSidebarNavItem>
				)}
			</div>
		</BaseSidebar>
	);
};
