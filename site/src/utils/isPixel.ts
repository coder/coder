/** Whether Pixel is capturing the current page. */
export function isPixel(): boolean {
	return "__PIXEL__" in window && typeof window.__PIXEL__ === "object";
}
