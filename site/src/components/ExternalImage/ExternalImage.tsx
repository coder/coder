import { useAppearance } from "#/theme/appearance";
import { getBuiltinImageRenderSrc } from "#/theme/builtinImages";
import { getExternalImageStylesFromUrl } from "#/theme/externalImages";

export const ExternalImage: React.FC<React.ComponentProps<"img">> = ({
	style,
	alt = "",
	src,
	...props
}) => {
	const { externalImages } = useAppearance();

	return (
		<img
			alt={alt}
			src={getBuiltinImageRenderSrc(src)}
			style={{
				...getExternalImageStylesFromUrl(externalImages, src),
				...style,
			}}
			{...props}
		/>
	);
};
