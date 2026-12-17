type BannerTextProps = {
	title: React.ReactNode;
	children?: React.ReactNode;
};

/** The text of a foundation banner: a bold first sentence, then the rest. */
export const BannerText: React.FC<BannerTextProps> = ({ title, children }) => {
	return (
		<div className="flex flex-wrap items-baseline gap-x-1">
			<div className="font-semibold text-content-primary">{title}</div>
			{children && <div className="text-content-secondary">{children}</div>}
		</div>
	);
};
