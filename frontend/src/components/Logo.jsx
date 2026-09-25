// ROBSTOR logo: red circle with a white "R" (vector, traced from the brand mark).
import React from "react";

export const LOGO_PATH =
  "M310 848 L400 505 C415 450 465 405 530 405 L785 405 C870 405 940 470 940 575 C940 650 890 722 790 722 L733 725 " +
  "L863 848 L650 848 L565 757 C540 730 530 700 532 668 C535 610 570 580 620 580 L775 580 C790 580 797 572 795 564 " +
  "C792 555 785 551 775 551 L625 551 C565 551 525 580 512 630 L457 848 Z";

export default function Logo({ size = 34, title = "ROBSTOR" }) {
  return (
    <svg width={size} height={size} viewBox="155 155 940 940" role="img" aria-label={title} style={{ display: "block", flex: "none" }}>
      <circle cx="625" cy="625" r="470" fill="#E41E24" />
      <path d={LOGO_PATH} fill="#fff" />
    </svg>
  );
}
