import type { BookingItem, ClinicRole } from "./types";

const ROLE_RANK: Record<ClinicRole, number> = {
  VIEWER: 0,
  RECEPTIONIST: 1,
  CLINIC_ADMIN: 2,
};

export function roleAtLeast(role: ClinicRole | null | undefined, required: ClinicRole): boolean {
  if (!role) return false;
  return ROLE_RANK[role] >= ROLE_RANK[required];
}

export function canMutateBookings(role: ClinicRole | null | undefined): boolean {
  return roleAtLeast(role, "RECEPTIONIST");
}

export function canRunAdminOps(role: ClinicRole | null | undefined): boolean {
  return roleAtLeast(role, "CLINIC_ADMIN");
}

export function formatVND(amount: number): string {
  return `${Math.round(amount || 0).toLocaleString("en-US")} ₫`;
}

export function fmtHHMM(iso: string): string {
  const d = new Date(iso);
  return `${String(d.getUTCHours()).padStart(2, "0")}:${String(d.getUTCMinutes()).padStart(2, "0")}`;
}

export function filterActiveBookings(bookings: BookingItem[]): BookingItem[] {
  return bookings.filter((b) => b.status !== "CANCELLED");
}

export function utilizationBarClass(pct: number): string {
  if (pct >= 70) return "bg-rose-500";
  if (pct >= 45) return "bg-amber-400";
  return "bg-emerald-500";
}

export function computeLaneBlockPct(
  startIso: string,
  endIso: string,
  bufferEndIso: string,
  dayStartHour = 9,
  dayEndHour = 19
): { leftPct: number; treatWidthPct: number; bufWidthPct: number } {
  const totalMin = (dayEndHour - dayStartHour) * 60;
  const toMin = (iso: string) => {
    const d = new Date(iso);
    return d.getUTCHours() * 60 + d.getUTCMinutes() - dayStartHour * 60;
  };
  const startM = Math.max(0, toMin(startIso));
  const endM = Math.min(totalMin, toMin(endIso));
  const bufEndM = Math.min(totalMin, toMin(bufferEndIso));
  return {
    leftPct: (startM / totalMin) * 100,
    treatWidthPct: Math.max(2, ((endM - startM) / totalMin) * 100),
    bufWidthPct: Math.max(0, ((bufEndM - endM) / totalMin) * 100),
  };
}
