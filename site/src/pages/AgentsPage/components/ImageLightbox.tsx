import { Lightbox } from "./Lightbox";

type ImageLightboxProps = {
	src: string;
	onClose: () => void;
	onCloseAutoFocus?: (event: Event) => void;
	onKeyDown?: React.KeyboardEventHandler<HTMLDivElement>;
	animateOverlay?: boolean;
};

export const ImageLightbox: React.FC<ImageLightboxProps> = ({
	src,
	...dialogProps
}) => {
	return (
		<Lightbox title="Image preview" {...dialogProps}>
			<img
				src={src}
				alt="Attachment preview"
				className="max-h-[85vh] max-w-[90vw] rounded object-contain"
			/>
		</Lightbox>
	);
};
