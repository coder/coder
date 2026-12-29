import { Link, useLocation } from "react-router";
import { normalizeLocationSearch } from "./ChatsSidebar/locationSearch";

type LinkWithSearchProps = Omit<React.ComponentProps<typeof Link>, "to"> & {
	pathname: string;
};

/** Preserves the current sidebar filters when linking to another pathname. */
export const LinkWithSearch: React.FC<LinkWithSearchProps> = ({
	pathname,
	...props
}) => {
	const location = useLocation();
	return (
		<Link
			{...props}
			to={{ pathname, search: normalizeLocationSearch(location.search) }}
		/>
	);
};
