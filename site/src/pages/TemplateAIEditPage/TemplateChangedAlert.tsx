import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";

/** Warns that the draft started from a version that is no longer active. */
export const TemplateChangedAlert: React.FC = () => (
	<Alert severity="warning">
		<AlertTitle>The template changed since this draft started</AlertTitle>
		<AlertDescription>
			Another version became active after you opened this session. This draft
			does not include its changes.
		</AlertDescription>
	</Alert>
);
