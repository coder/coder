import { Link as RouterLink } from "react-router";
import { Link } from "#/components/Link/Link";

type TitleLinkProps = {
	to: string;
	children: React.ReactNode;
};

/**
 * Links a table row's AvatarData title to the row's page while keeping the
 * title's color, weight, and alignment in every link state.
 */
export const TitleLink: React.FC<TitleLinkProps> = ({ to, children }) => {
	return (
		<Link
			asChild
			showExternalIcon={false}
			className="pl-0 font-semibold text-inherit visited:text-inherit"
		>
			<RouterLink to={to}>{children}</RouterLink>
		</Link>
	);
};
