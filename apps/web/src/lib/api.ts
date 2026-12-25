import { formatVND } from "./matrix-helpers";
import type {
  AuditLogItem,
  AuthSession,
  AuthUser,
  AvailableSlot,
  BookingItem,
  CommissionsResponse,
  PackageItem,
  RaceTestResult,
  ResourcesResponse,
  UtilizationReport,
  WaitlistEntry,
  WaitlistMatch,
} from "./types";

const API_BASE = import.meta.env.VITE_API_URL || "http://127.0.0.1:8085";
const SESSION_KEY = "slotmatrix_v2_session";

export function getStoredSession(): AuthSession | null {
  if (typeof window === "undefined") return null;
  try {
    const raw = window.localStorage.getItem(SESSION_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as AuthSession;
    if (parsed?.token && parsed?.user?.email && parsed?.user?.role) {
      return parsed;
    }
    return null;
  } catch {
    return null;
  }
}

export function saveSession(session: AuthSession): void {
  if (typeof window === "undefined") return;
  window.localStorage.setItem(SESSION_KEY, JSON.stringify(session));
}

export function clearSession(): void {
  if (typeof window === "undefined") return;
  window.localStorage.removeItem(SESSION_KEY);
}

export function buildSseUrl(token: string): string {
  return `${API_BASE}/v1/events/stream?token=${encodeURIComponent(token)}`;
}

async function apiFetch<T>(
  path: string,
  init: RequestInit = {},
  opts: { auth?: boolean } = { auth: true }
): Promise<T> {
  const headers = new Headers(init.headers ?? {});
  if (opts.auth !== false) {
    const session = getStoredSession();
    if (session?.token) {
      headers.set("Authorization", `Bearer ${session.token}`);
    }
  }
  const res = await fetch(`${API_BASE}${path}`, { ...init, headers });
  if (!res.ok) {
    if (res.status === 401 && opts.auth !== false) {
      clearSession();
    }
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

export async function loginWithPassword(email: string, password: string): Promise<AuthSession> {
  const data = await apiFetch<AuthSession>(
    "/v1/auth/login",
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email, password }),
    },
    { auth: false }
  );
  saveSession(data);
  return data;
}

export const fetchMe = () => apiFetch<AuthUser>("/v1/auth/me");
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
  return apiFetch<{ booking: { id: number; bookingCode: string; sessionValueVnd: number } }>(
    "/v1/bookings",
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
}

export async function rescheduleBooking(
  id: number,
  payload: {
    startAt: string;
    specialistId?: number;
    roomId?: number;
    equipmentId?: number | null;
    notes?: string;
  }
) {
  return apiFetch<{ bookingId: number; bookingCode: string; startAt: string }>(
    `/v1/bookings/${id}/reschedule`,
    {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
}

export const completeBooking = (id: number) =>
  apiFetch<{ specialistAmountVnd: number; consultantAmountVnd: number }>(
    `/v1/bookings/${id}/complete`,
    { method: "POST" }
  );

export const cancelBooking = (id: number) =>
  apiFetch<{
    packageRefunded: boolean;
    slotReleased: boolean;
    waitlistMatches: WaitlistMatch[];
  }>(`/v1/bookings/${id}/cancel`, { method: "POST" });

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

export async function createPackage(payload: {
  customerName: string;
  customerPhone: string;
  serviceId: number;
  packageName: string;
  totalSessions: number;
  pricePerSessionVnd: number;
}) {
  return apiFetch<{ package: { id: number; packageName: string } }>("/v1/packages", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
}

export const fetchCommissions = () => apiFetch<CommissionsResponse>("/v1/commissions");

export async function fetchWaitlist(): Promise<WaitlistEntry[]> {
  const data = await apiFetch<{ waitlist: WaitlistEntry[] }>("/v1/waitlist");
  return data.waitlist;
}

export async function createWaitlist(payload: {
  customerName: string;
  customerPhone: string;
  serviceId: number;
  preferredDate: string;
  preferredWindow: string;
  notes?: string;
}) {
  return apiFetch<{ entry: { id: number } }>("/v1/waitlist", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
}

export const cancelWaitlist = (id: number) =>
  apiFetch<{ id: number; status: string }>(`/v1/waitlist/${id}/cancel`, { method: "POST" });

export const fetchUtilization = (date: string) =>
  apiFetch<UtilizationReport>(`/v1/analytics/utilization?date=${encodeURIComponent(date)}`);

export async function fetchAuditLogs(): Promise<AuditLogItem[]> {
  const data = await apiFetch<{ logs: AuditLogItem[] }>("/v1/audit-logs");
  return data.logs;
}

export async function downloadCsv(path: string, filename: string): Promise<string> {
  const session = getStoredSession();
  const headers = new Headers();
  if (session?.token) headers.set("Authorization", `Bearer ${session.token}`);
  const res = await fetch(`${API_BASE}${path}`, { headers });
  if (!res.ok) throw new Error(`CSV export failed (HTTP ${res.status})`);
  const text = await res.text();
  if (typeof window !== "undefined") {
    const blob = new Blob([text], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }
  return text;
}

export { formatVND };
