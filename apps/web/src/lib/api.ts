import type {
  AvailableSlot,
  BookingItem,
  CommissionsResponse,
  PackageItem,
  RaceTestResult,
  ResourcesResponse,
} from "./types";

const API_BASE = import.meta.env.VITE_API_URL || "http://localhost:8085";

async function apiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, init);
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    try {
      const data = await res.json();
      if (data?.error) msg = data.error;
    } catch {
      // ignore
    }
    throw new Error(msg);
  }
  return res.json() as Promise<T>;
}

export const fetchResources = () => apiFetch<ResourcesResponse>("/v1/resources");

export async function fetchBookings(date: string): Promise<BookingItem[]> {
  const data = await apiFetch<{ bookings: BookingItem[] }>(
    `/v1/bookings?date=${encodeURIComponent(date)}`
  );
  return data.bookings;
}

export async function fetchAvailability(
  date: string,
  serviceId: number
): Promise<AvailableSlot[]> {
  const data = await apiFetch<{ slots: AvailableSlot[] }>(
    `/v1/availability?date=${encodeURIComponent(date)}&serviceId=${serviceId}`
  );
  return data.slots;
}

export async function createBooking(payload: {
  customerName: string;
  customerPhone: string;
  consultantName: string;
  serviceId: number;
  specialistId: number;
  roomId: number;
  equipmentId?: number;
  packageId?: number;
  startAt: string;
  notes?: string;
}) {
  return apiFetch<{ booking: { id: number; bookingCode: string } }>("/v1/bookings", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
}

export const completeBooking = (id: number) =>
  apiFetch<{ specialistAmountVnd: number; consultantAmountVnd: number }>(
    `/v1/bookings/${id}/complete`,
    { method: "POST" }
  );

export const cancelBooking = (id: number) =>
  apiFetch<{ packageRefunded: boolean; slotReleased: boolean }>(
    `/v1/bookings/${id}/cancel`,
    { method: "POST" }
  );

export const runRaceTest = (payload: {
  concurrency: number;
  serviceId: number;
  specialistId: number;
  roomId: number;
  equipmentId?: number;
  startAt: string;
  bypassRedisLock: boolean;
}) =>
  apiFetch<RaceTestResult>("/v1/bookings/race-test", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });

export async function fetchPackages(): Promise<PackageItem[]> {
  const data = await apiFetch<{ packages: PackageItem[] }>("/v1/packages");
  return data.packages;
}

export const fetchCommissions = () => apiFetch<CommissionsResponse>("/v1/commissions");

export function formatVND(amount: number): string {
  return `${amount.toLocaleString("en-US")} ₫`;
}
