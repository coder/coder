import { Avatar } from "#/components/Avatar/Avatar";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { UserDropdownContent } from "#/modules/dashboard/Navbar/UserDropdown/UserDropdownContent";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { UsageIndicator } from "../../UsageIndicator";

export const UserSidebarFooter: React.FC = () => {
	const { user, signOut } = useAuthenticated();
	const { appearance, buildInfo } = useDashboard();

	return (
		<div className="hidden sm:block">
			{/* This footer is resizable, so child sizing must follow its container width instead of the viewport. */}
			<div className="@container flex min-w-0 items-center gap-2 p-2">
				<DropdownMenu>
					<DropdownMenuTrigger asChild>
						<Button
							variant="subtle"
							aria-label={`Account menu for ${user.name || user.username}`}
							className="min-w-0 flex-1 justify-start gap-2 px-2 text-left font-normal hover:bg-surface-tertiary/50 data-[state=open]:bg-surface-tertiary/50"
						>
							<Avatar
								fallback={user.username}
								src={user.avatar_url}
								size="sm"
							/>
							<span className="min-w-0 flex-1 truncate text-sm text-content-secondary">
								{user.name || user.username}
							</span>
						</Button>
					</DropdownMenuTrigger>
					<DropdownMenuContent align="start" className="w-65">
						<UserDropdownContent
							user={user}
							buildInfo={buildInfo}
							supportLinks={
								appearance.support_links?.filter(
									(link) => link.location !== "navbar",
								) ?? []
							}
							onSignOut={signOut}
						/>
					</DropdownMenuContent>
				</DropdownMenu>
				<UsageIndicator />
			</div>
		</div>
	);
};
