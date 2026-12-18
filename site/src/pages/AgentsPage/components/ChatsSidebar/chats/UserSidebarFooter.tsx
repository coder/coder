import { Avatar } from "#/components/Avatar/Avatar";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { AccountMenu } from "../../AccountMenu";
import { UsageIndicator } from "../../UsageIndicator";

export const UserSidebarFooter: React.FC = () => {
	const { user } = useAuthenticated();

	return (
		<div className="hidden border-t sm:block">
			{/* This footer is resizable, so child sizing must follow its container width instead of the viewport. */}
			<div className="flex min-w-0 items-stretch @container">
				<AccountMenu>
					<button
						type="button"
						aria-label={`Account menu for ${user.name || user.username}`}
						className="flex min-w-0 flex-1 items-center gap-2 bg-transparent cursor-pointer px-3 py-3 text-left hover:bg-surface-tertiary/50 transition-colors focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-content-link"
					>
						<Avatar fallback={user.username} src={user.avatar_url} size="sm" />
						<span className="min-w-0 flex-1 truncate text-sm text-content-secondary">
							{user.name || user.username}
						</span>
					</button>
				</AccountMenu>
				<UsageIndicator />
			</div>
		</div>
	);
};
