import { useState } from "react";
import type { BannerConfig } from "#/api/typesGenerated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { AnnouncementBannerView } from "./AnnouncementBannerView";

export const AnnouncementBanners: React.FC = () => {
	const { appearance, entitlements } = useDashboard();
	const [selectedIndex, setSelectedIndex] = useState(0);

	const isEntitled =
		entitlements.features.appearance.entitlement !== "not_entitled";
	if (!isEntitled) {
		return null;
	}

	const banners = appearance.announcement_banners.filter(
		(banner): banner is Required<BannerConfig> =>
			banner.enabled &&
			Boolean(banner.message) &&
			Boolean(banner.background_color),
	);
	if (banners.length === 0) {
		return null;
	}

	// Several banners share one slot so they never stack and crowd the page.
	// The modulo keeps the index valid when an admin removes banners.
	const index = selectedIndex % banners.length;
	const banner = banners[index];

	return (
		// A carousel landmark with the count tells screen reader users how many
		// banners exist, because only the current one is in the DOM.
		<section
			aria-label={
				banners.length > 1 ? `${banners.length} announcements` : "Announcements"
			}
			aria-roledescription={banners.length > 1 ? "carousel" : undefined}
		>
			<AnnouncementBannerView
				message={banner.message}
				backgroundColor={banner.background_color}
				pagination={
					banners.length > 1
						? {
								index,
								total: banners.length,
								onPrevious: () =>
									setSelectedIndex(
										(index - 1 + banners.length) % banners.length,
									),
								onNext: () => setSelectedIndex((index + 1) % banners.length),
							}
						: undefined
				}
			/>
		</section>
	);
};
