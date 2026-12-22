import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, RouterProvider } from "react-router";
import { PaywallPremium } from "./PaywallPremium";
import { PaywallSmall } from "./PaywallSmall";

it.each([
	{ variant: "premium", Paywall: PaywallPremium },
	{ variant: "small", Paywall: PaywallSmall },
])(
	"opens premium settings in the same tab from the $variant paywall",
	async ({ Paywall }) => {
		const user = userEvent.setup();
		const router = createMemoryRouter([
			{
				path: "/",
				element: <Paywall message="Workspace Proxies" canViewPremium />,
			},
			{ path: "/deployment/premium", element: null },
		]);
		render(<RouterProvider router={router} />);

		await user.click(
			screen.getByRole("link", { name: "Start trial for free" }),
		);

		expect(router.state.location.pathname).toBe("/deployment/premium");
	},
);
