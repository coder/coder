type SecondaryTextProps = {
	children: React.ReactNode;
};

/** A line of secondary text on the foundation pages. */
export const SecondaryText: React.FC<SecondaryTextProps> = ({ children }) => {
	return <p className="m-0 text-sm text-content-secondary">{children}</p>;
};
