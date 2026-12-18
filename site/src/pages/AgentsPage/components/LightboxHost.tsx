import { createContext, Fragment, useContext, useState } from "react";

type RenderLightbox = (close: () => void) => React.ReactNode;

type OpenLightbox = { render: RenderLightbox; key: number; close: () => void };

const LightboxHostContext = createContext<
	((render: RenderLightbox) => void) | undefined
>(undefined);

/**
 * Holds one lightbox: opening one while another is open does nothing, so a
 * text preview whose fetch resolves late cannot replace one opened since.
 */
const useLightboxSlot = () => {
	const [slot, setSlot] = useState<{
		render: RenderLightbox | null;
		opens: number;
	}>({ render: null, opens: 0 });
	return {
		openLightbox: (render: RenderLightbox) =>
			setSlot((slot) =>
				slot.render ? slot : { render, opens: slot.opens + 1 },
			),
		lightbox: slot.render && {
			render: slot.render,
			key: slot.opens,
			close: () => setSlot((slot) => ({ ...slot, render: null })),
		},
	};
};

/**
 * Renders the lightbox {@link useLightbox} returned, if one is open. Each
 * open mounts a new lightbox, so one that replaces another in the same update
 * does not keep its scroll position.
 */
export const LightboxSlot: React.FC<{ lightbox: OpenLightbox | null }> = ({
	lightbox,
}) =>
	lightbox && (
		<Fragment key={lightbox.key}>{lightbox.render(lightbox.close)}</Fragment>
	);

/**
 * Renders the lightbox a descendant opens with {@link useLightbox}, so it
 * stays open while the content that opened it unmounts.
 */
export const LightboxHost: React.FC<React.PropsWithChildren> = ({
	children,
}) => {
	const { openLightbox, lightbox } = useLightboxSlot();
	return (
		<LightboxHostContext value={openLightbox}>
			{children}
			<LightboxSlot lightbox={lightbox} />
		</LightboxHostContext>
	);
};

/**
 * Opens a lightbox in the nearest {@link LightboxHost}. Outside one, the
 * caller renders the returned `lightbox` in a {@link LightboxSlot}.
 */
export const useLightbox = () => {
	const openInHost = useContext(LightboxHostContext);
	const own = useLightboxSlot();
	return openInHost ? { openLightbox: openInHost, lightbox: null } : own;
};
