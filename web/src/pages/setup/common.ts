// What the Setup screen's sections share.
export const alertClass = "m-0 rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";

export const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// The words and badge colours of a connection's or server's state; each
// pair passes 4.5:1.
export const stateBadge = {
  up: { label: "Up", badge: "text-[#166534] bg-[#DCFCE7]" },
  down: { label: "Down", badge: "text-[#991B1B] bg-[#FEE2E2]" },
} as const;
