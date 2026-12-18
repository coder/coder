/**
 * Reports whether the page is shown inside a frame. The parent page
 * controls how a framed page looks, so the user may not see what they
 * click on.
 */
export const isFramed = (): boolean => window.top !== window.self;
