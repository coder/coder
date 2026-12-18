import { ProductLogo } from "../Icons/ProductLogo";

type WelcomeProps = Readonly<
	React.PropsWithChildren<{
		className?: string;
		/** Lets a page move focus to the heading. */
		headingRef?: React.Ref<HTMLHeadingElement>;
	}>
>;
export const Welcome: React.FC<WelcomeProps> = ({
	children,
	className,
	headingRef,
}) => {
	return (
		<div className={className}>
			<div className="flex justify-center pb-1">
				<ProductLogo />
			</div>

			<h1
				ref={headingRef}
				tabIndex={headingRef ? -1 : undefined}
				className="text-3xl font-semibold m-0 flex justify-center items-center text-center leading-snug focus:outline-hidden"
			>
				{children || "Welcome to Coder"}
			</h1>
		</div>
	);
};
