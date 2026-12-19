import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { UserDropdownContent } from "#/modules/dashboard/Navbar/UserDropdown/UserDropdownContent";
import { useDashboard } from "#/modules/dashboard/useDashboard";

type AccountMenuProps = {
	/** The trigger button. It receives the menu's open state attributes. */
	children: React.ReactNode;
};

/**
 * The signed-in user's account menu on the agents page: account
 * settings, support links, build info, and sign out.
 */
export const AccountMenu: React.FC<AccountMenuProps> = ({ children }) => {
	const { user, signOut } = useAuthenticated();
	const { appearance, buildInfo } = useDashboard();

	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>{children}</DropdownMenuTrigger>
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
	);
};
