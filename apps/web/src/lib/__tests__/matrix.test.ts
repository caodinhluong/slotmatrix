import { describe, expect, it } from "vitest";
import {
  canMutateBookings,
  canRunAdminOps,
  computeLaneBlockPct,
  filterActiveBookings,
  fmtHHMM,
  formatVND,
  roleAtLeast,
  utilizationBarClass,
} from "../matrix-helpers";
import type { BookingItem } from "../types";

describe("SlotMatrix RBAC, Timeline Geometry & Utilization Helpers", () => {
  it("enforces three-tier clinic role hierarchy", () => {
    expect(roleAtLeast("CLINIC_ADMIN", "VIEWER")).toBe(true);
    expect(roleAtLeast("CLINIC_ADMIN", "RECEPTIONIST")).toBe(true);
    expect(roleAtLeast("CLINIC_ADMIN", "CLINIC_ADMIN")).toBe(true);

    expect(canMutateBookings("VIEWER")).toBe(false);
    expect(canMutateBookings("RECEPTIONIST")).toBe(true);
    expect(canMutateBookings("CLINIC_ADMIN")).toBe(true);

    expect(canRunAdminOps("VIEWER")).toBe(false);
    expect(canRunAdminOps("RECEPTIONIST")).toBe(false);
    expect(canRunAdminOps("CLINIC_ADMIN")).toBe(true);
    expect(roleAtLeast(null, "VIEWER")).toBe(false);
  });

  it("computes 3D timeline treatment + sterilization buffer geometry percentages", () => {
    // 10:00..10:45 + 15m buffer (11:00) on a 09:00..19:00 (600m) grid
    const block = computeLaneBlockPct(
      "2026-12-25T10:00:00Z",
      "2026-12-25T10:45:00Z",
      "2026-12-25T11:00:00Z"
    );
    expect(block.leftPct).toBeCloseTo(10.0, 2); // 60/600 = 10%
    expect(block.treatWidthPct).toBeCloseTo(7.5, 2); // 45/600 = 7.5%
    expect(block.bufWidthPct).toBeCloseTo(2.5, 2); // 15/600 = 2.5%
  });

  it("formats VND currency, UTC HH:MM times, filters active bookings, and maps utilization colors", () => {
    expect(formatVND(3200000)).toBe("3,200,000 ₫");
    expect(fmtHHMM("2026-12-25T09:30:00Z")).toBe("09:30");

    const sample = [
      { id: 1, status: "CONFIRMED" },
      { id: 2, status: "COMPLETED" },
      { id: 3, status: "CANCELLED" },
    ] as BookingItem[];
    expect(filterActiveBookings(sample)).toHaveLength(2);

    expect(utilizationBarClass(75)).toContain("rose");
    expect(utilizationBarClass(50)).toContain("amber");
    expect(utilizationBarClass(20)).toContain("emerald");
  });
});
