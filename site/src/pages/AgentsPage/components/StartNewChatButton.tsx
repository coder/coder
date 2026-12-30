import { SquarePenIcon } from "lucide-react";
import { Link } from "react-router";
import { Button } from "#/components/Button/Button";

type StartNewChatButtonProps = {
	show: boolean;
	search: string;
};

/** Renders the compact action that opens a fresh Agents composer. */
export const StartNewChatButton: React.FC<StartNewChatButtonProps> = ({
	show,
	search,
}) => {
	if (!show) {
		return null;
	}

	return (
		<Button
			asChild
			variant="subtle"
			size="icon-md"
			className="text-content-secondary hover:text-content-primary sm:hidden"
		>
			<Link
				to={{
					pathname: "/agents",
					search,
				}}
				aria-label="Start a new chat"
			>
				<SquarePenIcon />
			</Link>
		</Button>
	);
};
