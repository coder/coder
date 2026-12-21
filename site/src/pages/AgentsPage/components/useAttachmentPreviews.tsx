import { useAttachmentGallery } from "./attachmentGallery";
import type { PreviewTextAttachment } from "./ChatConversation/AttachmentBlocks";
import { ImageLightbox } from "./ImageLightbox";
import { useLightbox } from "./LightboxHost";
import { TextPreviewDialog } from "./TextPreviewDialog";

/**
 * Opens the image and text previews of one list of attachments in a lightbox.
 * The owner wraps the list in an AttachmentGalleryProvider with `gallery`, and
 * outside a LightboxHost also renders `lightbox` in a LightboxSlot.
 */
export const useAttachmentPreviews = () => {
	const gallery = useAttachmentGallery();
	const { openLightbox, lightbox } = useLightbox();
	return {
		gallery,
		lightbox,
		openImagePreview: (src: string, trigger: HTMLButtonElement) => {
			openLightbox((close) => (
				<ImageLightbox src={src} {...gallery.dialogProps(trigger, close)} />
			));
		},
		openTextPreview: (
			{ content, fileName, mediaType }: PreviewTextAttachment,
			trigger: HTMLButtonElement,
		) => {
			openLightbox((close) => (
				<TextPreviewDialog
					content={content}
					fileName={fileName}
					mediaType={mediaType}
					{...gallery.dialogProps(trigger, close)}
				/>
			));
		},
	};
};
