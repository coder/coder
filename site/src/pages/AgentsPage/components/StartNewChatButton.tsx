import { SquarePenIcon } from "lucide-react";
import { Link } from "react-router";
import { Button } from "#/components/Button/Button";
import { buildNewChatSearch } from "../utils/navigation";

type StartNewChatButtonProps = {
	show: boolean;
	search: string;
	onPointerActivation?: () => void;
};

/** Renders the compact action that opens a fresh Agents composer. */
export const StartNewChatButton: React.FC<StartNewChatButtonProps> = ({
	show,
	search,
	onPointerActivation,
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
					search: buildNewChatSearch(search),
				}}
				aria-label="Start a new chat"
				onClick={(event) => {
					if (event.detail > 0) {
						onPointerActivation?.();
					}
				}}
			>
				<SquarePenIcon />
			</Link>
		</Button>
	);
};
