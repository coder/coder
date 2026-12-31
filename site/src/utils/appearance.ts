export const getApplicationName = (): string => {
	const c = document.head
		.querySelector("meta[name=application-name]")
		?.getAttribute("content");
	// Fallback to "Coder" if the application name is not available for some reason.
	// We need to check if the content does not look like `{{ .ApplicationName }}`
	// as it means that Coder is running in development mode.
	return c && !c.startsWith("{{ .") ? c : "Coder";
};

export const getLogoURL = (
	shape: "horizontal" | "square" = "horizontal",
): string => {
	const property = shape === "square" ? "square-logo-url" : "logo-url";
	const c = document.head
		.querySelector(`meta[property=${property}]`)
		?.getAttribute("content");
	return c && !c.startsWith("{{ .") ? c : "";
};
