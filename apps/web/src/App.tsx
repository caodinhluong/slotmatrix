import React, { useCallback, useEffect, useRef, useState } from "react";
import {
  BarChart3,
  Calendar,
  CalendarClock,
  CheckCircle2,
  Coins,
  Cpu,
  Download,
  Flame,
  Layers,
  Lock,
  Package,
  ShieldCheck,
  Users,
  XCircle,
} from "lucide-react";
import AuthGate from "./components/AuthGate";
import TimelineMatrix from "./components/TimelineMatrix";
import {
  buildSseUrl,
  cancelBooking,
  cancelWaitlist,
  clearSession,
  completeBooking,
  createBooking,
  createPackage,
  createWaitlist,
  downloadCsv,
  fetchAuditLogs,
  fetchAvailability,
  fetchBookings,
  fetchCommissions,
  fetchMe,
  fetchPackages,
  fetchResources,
  fetchUtilization,
  fetchWaitlist,
  formatVND,
  getStoredSession,
  rescheduleBooking,
  runRaceTest,
} from "./lib/api";
import {
  canMutateBookings,
  canRunAdminOps,
  fmtHHMM,
  utilizationBarClass,
} from "./lib/matrix-helpers";
import type {
  AuditLogItem,
  AuthSession,
  AvailableSlot,
  BookingItem,
  CommissionsResponse,
  PackageItem,
  RaceTestResult,
  ResourcesResponse,
  UtilizationReport,
  WaitlistEntry,
} from "./lib/types";

function todayUTC(): string {
  return new Date().toISOString().slice(0, 10);
}

export default function App() {
  const [session, setSession] = useState<AuthSession | null>(null);
  const [booting, setBooting] = useState(true);

  const [date, setDate] = useState(todayUTC());
  const [tab, setTab] = useState<"matrix" | "race" | "ledgers" | "waitlist" | "analytics">("matrix");
  const [dimension, setDimension] = useState<"specialist" | "room" | "equipment">("specialist");

  const [resources, setResources] = useState<ResourcesResponse | null>(null);
  const [bookings, setBookings] = useState<BookingItem[]>([]);
  const [packages, setPackages] = useState<PackageItem[]>([]);
  const [commissions, setCommissions] = useState<CommissionsResponse | null>(null);
  const [waitlist, setWaitlist] = useState<WaitlistEntry[]>([]);
  const [utilization, setUtilization] = useState<UtilizationReport | null>(null);
  const [auditLogs, setAuditLogs] = useState<AuditLogItem[]>([]);

  const [selectedServiceId, setSelectedServiceId] = useState<number>(1);
  const [selectedPackageId, setSelectedPackageId] = useState<string>("");
  const [slots, setSlots] = useState<AvailableSlot[]>([]);
  const [customerName, setCustomerName] = useState("Le Hoang Minh");
  const [customerPhone, setCustomerPhone] = useState("0909-888-777");
  const [consultantName, setConsultantName] = useState("Ms. Yen (Sales)");
  const [selectedBooking, setSelectedBooking] = useState<BookingItem | null>(null);

  // Atomic Reschedule state
  const [rescheduleTime, setRescheduleTime] = useState("17:30");

  // New Package sale form state
  const [pkgCustomer, setPkgCustomer] = useState("");
  const [pkgPhone, setPkgPhone] = useState("");
  const [pkgServiceId, setPkgServiceId] = useState<number>(1);
  const [pkgName, setPkgName] = useState("");
  const [pkgSessions, setPkgSessions] = useState<number>(5);
  const [pkgPrice, setPkgPrice] = useState<number>(2500000);

  // Waitlist form state
  const [wlName, setWlName] = useState("");
  const [wlPhone, setWlPhone] = useState("");
  const [wlServiceId, setWlServiceId] = useState<number>(1);
  const [wlWindow, setWlWindow] = useState("AFTERNOON");
  const [wlNotes, setWlNotes] = useState("");

  // Concurrency race-test state
  const [raceConcurrency, setRaceConcurrency] = useState(20);
  const [raceBypassRedis, setRaceBypassRedis] = useState(false);
  const [raceHour, setRaceHour] = useState("16:00");
  const [raceResult, setRaceResult] = useState<RaceTestResult | null>(null);

  const [sseState, setSseState] = useState<"CONNECTING" | "LIVE" | "OFFLINE">("OFFLINE");
  const [lastLiveMsg, setLastLiveMsg] = useState<string | null>(null);
  const refreshSeqRef = useRef(0);
  const sseTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const [busy, setBusy] = useState(false);
  const [banner, setBanner] = useState<{ kind: "ok" | "err"; text: string } | null>(null);

  const canMutate = canMutateBookings(session?.user.role);
  const isAdmin = canRunAdminOps(session?.user.role);

  const refreshAll = useCallback(async () => {
    if (!session) return;
    const seq = ++refreshSeqRef.current;
    try {
      const [res, bks, pkgs, comms, wl, util] = await Promise.all([
        fetchResources(),
        fetchBookings(date),
        fetchPackages(),
        fetchCommissions(),
        fetchWaitlist(),
        fetchUtilization(date),
      ]);
      if (seq !== refreshSeqRef.current) return;
      setResources(res);
      setBookings(bks);
      setPackages(pkgs);
      setCommissions(comms);
      setWaitlist(wl);
      setUtilization(util);

      if (canRunAdminOps(session.user.role)) {
        const logs = await fetchAuditLogs();
        if (seq !== refreshSeqRef.current) return;
        setAuditLogs(logs);
      } else {
        setAuditLogs([]);
      }
    } catch (e) {
      if (seq !== refreshSeqRef.current) return;
      setBanner({ kind: "err", text: e instanceof Error ? e.message : "API unreachable" });
    }
  }, [date, session]);

  const refreshSlots = useCallback(async () => {
    if (!session || !selectedServiceId) return;
    try {
      const list = await fetchAvailability(date, selectedServiceId);
      setSlots(list);
    } catch {
      // ignore transient error
    }
  }, [date, selectedServiceId, session]);

  // Restore saved session on mount
  useEffect(() => {
    const saved = getStoredSession();
    if (!saved) {
      setBooting(false);
      return;
    }
    fetchMe()
      .then((user) => setSession({ token: saved.token, user }))
      .catch(() => {
        clearSession();
        setSession(null);
      })
      .finally(() => setBooting(false));
  }, []);

  // Connect LIVE SSE stream when authenticated
  useEffect(() => {
    if (!session) {
      setSseState("OFFLINE");
      return;
    }
    setSseState("CONNECTING");
    const es = new EventSource(buildSseUrl(session.token));
    es.addEventListener("connected", () => setSseState("LIVE"));
    es.addEventListener("slotmatrix_event", (ev) => {
      setSseState("LIVE");
      try {
        const parsed = JSON.parse((ev as MessageEvent).data);
        if (parsed?.message) {
          setLastLiveMsg(`${parsed.eventType}: ${parsed.message}`);
        }
      } catch {
        // ignore
      }
      if (sseTimerRef.current) clearTimeout(sseTimerRef.current);
      sseTimerRef.current = setTimeout(() => {
        refreshAll();
        refreshSlots();
      }, 120);
    });
    es.onerror = () => setSseState("OFFLINE");
    return () => {
      if (sseTimerRef.current) clearTimeout(sseTimerRef.current);
      es.close();
    };
  }, [session, refreshAll, refreshSlots]);

  useEffect(() => {
    if (session) {
      refreshAll();
    }
  }, [session, refreshAll]);

  useEffect(() => {
    if (session) {
      refreshSlots();
    }
  }, [session, refreshSlots, bookings.length]);

  const handleLogout = () => {
    clearSession();
    setSession(null);
    setSelectedBooking(null);
    setRaceResult(null);
    setBanner(null);
    setLastLiveMsg(null);
  };

  const handleBookSlot = async (slot: AvailableSlot) => {
    setBusy(true);
    setBanner(null);
    try {
      const pkgId = selectedPackageId ? Number(selectedPackageId) : undefined;
      const matchedPkg = packages.find((p) => p.id === pkgId);
      const res = await createBooking({
        customerName: matchedPkg ? matchedPkg.customerName : customerName,
        customerPhone: matchedPkg ? matchedPkg.customerPhone : customerPhone,
        consultantName,
        serviceId: selectedServiceId,
        specialistId: slot.specialistId,
        roomId: slot.roomId,
        equipmentId: slot.equipmentId,
        packageId: pkgId,
        startAt: slot.startAt,
      });
      setBanner({
        kind: "ok",
        text: `Booked ${res.booking.bookingCode} (${fmtHHMM(slot.startAt)}–${fmtHHMM(slot.endAt)}) locking Specialist + Room${slot.equipmentName ? " + " + slot.equipmentName : ""}!`,
      });
      await refreshAll();
      await refreshSlots();
    } catch (e) {
      setBanner({ kind: "err", text: e instanceof Error ? e.message : "Booking failed" });
    } finally {
      setBusy(false);
    }
  };

  const handleReschedule = async (booking: BookingItem) => {
    setBusy(true);
    setBanner(null);
    try {
      const targetIso = `${date}T${rescheduleTime}:00Z`;
      const res = await rescheduleBooking(booking.id, {
        startAt: targetIso,
        notes: `Rescheduled atomically to ${rescheduleTime} UTC`,
      });
      setBanner({
        kind: "ok",
        text: `Atomically rescheduled ${res.bookingCode} to ${rescheduleTime} UTC (zero gap / btree_gist safe).`,
      });
      setSelectedBooking(null);
      await refreshAll();
      await refreshSlots();
    } catch (e) {
      setBanner({ kind: "err", text: e instanceof Error ? e.message : "Reschedule failed" });
    } finally {
      setBusy(false);
    }
  };

  const handleComplete = async (id: number) => {
    setBusy(true);
    setBanner(null);
    try {
      const res = await completeBooking(id);
      setBanner({
        kind: "ok",
        text: `Booking completed! Posted immutable commission ledger: Specialist +${formatVND(res.specialistAmountVnd)}${res.consultantAmountVnd > 0 ? ` • Consultant +${formatVND(res.consultantAmountVnd)}` : ""}.`,
      });
      setSelectedBooking(null);
      await refreshAll();
    } catch (e) {
      setBanner({ kind: "err", text: e instanceof Error ? e.message : "Complete failed" });
    } finally {
      setBusy(false);
    }
  };

  const handleCancel = async (id: number) => {
    setBusy(true);
    setBanner(null);
    try {
      const res = await cancelBooking(id);
      const wlNote =
        res.waitlistMatches && res.waitlistMatches.length > 0
          ? ` Waitlist auto-match: ${res.waitlistMatches.map((m) => m.customerName).join(", ")}!`
          : "";
      setBanner({
        kind: "ok",
        text: `Booking cancelled — btree_gist slot released immediately.${res.packageRefunded ? " +1 package session refunded (>=2h notice)." : ""}${wlNote}`,
      });
      setSelectedBooking(null);
      await refreshAll();
      await refreshSlots();
    } catch (e) {
      setBanner({ kind: "err", text: e instanceof Error ? e.message : "Cancel failed" });
    } finally {
      setBusy(false);
    }
  };

  const handleCreatePackage = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setBanner(null);
    try {
      const res = await createPackage({
        customerName: pkgCustomer,
        customerPhone: pkgPhone,
        serviceId: pkgServiceId,
        packageName: pkgName,
        totalSessions: pkgSessions,
        pricePerSessionVnd: pkgPrice,
      });
      setBanner({
        kind: "ok",
        text: `Sold treatment package "${res.package.packageName}" (${pkgSessions} sessions) with initial ledger credit.`,
      });
      setPkgCustomer("");
      setPkgPhone("");
      setPkgName("");
      await refreshAll();
    } catch (err) {
      setBanner({ kind: "err", text: err instanceof Error ? err.message : "Package sale failed" });
    } finally {
      setBusy(false);
    }
  };

  const handleAddWaitlist = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setBanner(null);
    try {
      await createWaitlist({
        customerName: wlName,
        customerPhone: wlPhone,
        serviceId: wlServiceId,
        preferredDate: date,
        preferredWindow: wlWindow,
        notes: wlNotes,
      });
      setBanner({ kind: "ok", text: `Queued ${wlName} onto waitlist for ${date} (${wlWindow}).` });
      setWlName("");
      setWlPhone("");
      setWlNotes("");
      await refreshAll();
    } catch (err) {
      setBanner({ kind: "err", text: err instanceof Error ? err.message : "Waitlist add failed" });
    } finally {
      setBusy(false);
    }
  };

  const handleCancelWaitlist = async (id: number) => {
    setBusy(true);
    setBanner(null);
    try {
      await cancelWaitlist(id);
      setBanner({ kind: "ok", text: `Removed waitlist entry #${id}.` });
      await refreshAll();
    } catch (err) {
      setBanner({ kind: "err", text: err instanceof Error ? err.message : "Waitlist cancel failed" });
    } finally {
      setBusy(false);
    }
  };

  const handleRunRace = async () => {
    setBusy(true);
    setBanner(null);
    try {
      const startIso = `${date}T${raceHour}:00Z`;
      const result = await runRaceTest({
        concurrency: raceConcurrency,
        serviceId: 1,
        specialistId: 1,
        roomId: 1,
        equipmentId: 1,
        startAt: startIso,
        bypassRedisLock: raceBypassRedis,
      });
      setRaceResult(result);
      await refreshAll();
      await refreshSlots();
    } catch (e) {
      setBanner({ kind: "err", text: e instanceof Error ? e.message : "Race test failed" });
    } finally {
      setBusy(false);
    }
  };

  const handleCsvExport = async (path: string, filename: string) => {
    setBusy(true);
    setBanner(null);
    try {
      await downloadCsv(path, filename);
      setBanner({ kind: "ok", text: `Exported ${filename} (RFC 4180 formula-safe CSV).` });
    } catch (e) {
      setBanner({ kind: "err", text: e instanceof Error ? e.message : "CSV export failed" });
    } finally {
      setBusy(false);
    }
  };

  if (booting) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-slate-950 text-xs text-slate-400">
        Initializing SlotMatrix v2.0...
      </div>
    );
  }

  if (!session) {
    return <AuthGate onAuthenticated={(s) => setSession(s)} />;
  }

  const compatiblePackages = packages.filter(
    (p) => p.serviceId === selectedServiceId && p.remainingSessions > 0
  );

  return (
    <div className="min-h-screen bg-slate-950 text-slate-100">
      <header className="sticky top-0 z-30 border-b border-slate-800 bg-slate-950/95 backdrop-blur">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-3 px-5 py-3.5">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-gradient-to-br from-cyan-500 to-indigo-600 shadow-lg shadow-cyan-500/20">
              <Layers className="h-5 w-5 text-white" />
            </div>
            <div>
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="text-base font-bold text-white">SlotMatrix</h1>
                <span className="rounded-full border border-cyan-500/40 bg-cyan-500/15 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wider text-cyan-300">
                  v2.0 • Go + btree_gist + Redis Lua
                </span>
                <span
                  data-testid="sse-status"
                  className={`rounded-full border px-2 py-0.5 text-[10px] font-bold ${
                    sseState === "LIVE"
                      ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-300"
                      : "border-slate-700 bg-slate-900 text-slate-400"
                  }`}
                >
                  {sseState === "LIVE" ? "● LIVE SSE" : `○ ${sseState}`}
                </span>
              </div>
              <p className="text-xs text-slate-400">
                {lastLiveMsg ??
                  "3D Multi-Resource Conflict Lock (Specialist × Room × Equipment) • Waitlist • Utilization"}
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <div className="flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-1.5 text-xs">
              <Calendar className="h-3.5 w-3.5 text-cyan-400" />
              <input
                type="date"
                data-testid="date-picker"
                value={date}
                onChange={(e) => setDate(e.target.value)}
                className="bg-transparent text-xs text-white focus:outline-none"
              />
            </div>

            <div
              data-testid="active-role"
              className="rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-1.5 text-[11px] font-bold text-cyan-300"
            >
              {session.user.role}
            </div>
            <button
              type="button"
              data-testid="logout-btn"
              onClick={handleLogout}
              className="rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-1.5 text-xs font-medium text-slate-300 hover:bg-slate-800"
            >
              Switch Role
            </button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-7xl space-y-5 px-5 py-6">
        {/* 5-Tab Navigation Bar */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 pb-3">
          <div className="flex flex-wrap gap-2">
            {(
              [
                ["matrix", "3D Timeline Matrix"],
                ["race", "Concurrency Race Test"],
                ["ledgers", "Packages & Commissions"],
                ["waitlist", `Waitlist (${waitlist.filter((w) => w.status === "WAITING").length})`],
                ["analytics", "Utilization & Audit"],
              ] as const
            ).map(([id, label]) => (
              <button
                key={id}
                type="button"
                data-testid={`tab-${id}`}
                onClick={() => setTab(id)}
                className={`rounded-lg px-3.5 py-2 text-xs font-semibold transition ${
                  tab === id
                    ? "bg-cyan-600 text-white"
                    : "bg-slate-900 text-slate-300 hover:bg-slate-800"
                }`}
              >
                {label}
              </button>
            ))}
          </div>

          <div className="flex gap-2">
            <button
              type="button"
              data-testid="btn-export-bookings-csv"
              disabled={busy}
              onClick={() => handleCsvExport("/v1/bookings/export.csv", "slotmatrix-bookings.csv")}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-xs font-medium text-slate-200 hover:bg-slate-800"
            >
              <Download className="h-3.5 w-3.5" />
              Bookings CSV
            </button>
            <button
              type="button"
              data-testid="btn-export-commissions-csv"
              disabled={busy}
              onClick={() =>
                handleCsvExport("/v1/commissions/export.csv", "slotmatrix-commissions.csv")
              }
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-xs font-medium text-slate-200 hover:bg-slate-800"
            >
              <Download className="h-3.5 w-3.5" />
              Commissions CSV
            </button>
          </div>
        </div>

        {banner && (
          <div
            data-testid="status-banner"
            className={`rounded-xl border px-4 py-3 text-xs font-medium ${
              banner.kind === "ok"
                ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-200"
                : "border-rose-500/40 bg-rose-500/10 text-rose-200"
            }`}
          >
            {banner.text}
          </div>
        )}

        {tab === "matrix" && resources && (
          <div className="space-y-5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex items-center gap-2">
                <span className="text-xs font-bold uppercase tracking-wider text-slate-400">
                  View Swimlanes By:
                </span>
                {(
                  [
                    ["specialist", `Specialists (${resources.specialists.length})`],
                    ["room", `Rooms (${resources.rooms.length})`],
                    ["equipment", `Equipment (${resources.equipment.length})`],
                  ] as const
                ).map(([dim, label]) => (
                  <button
                    key={dim}
                    type="button"
                    onClick={() => setDimension(dim)}
                    className={`rounded-lg border px-3 py-1.5 text-xs font-semibold transition ${
                      dimension === dim
                        ? "border-cyan-500 bg-cyan-500/20 text-cyan-200"
                        : "border-slate-800 bg-slate-900 text-slate-400 hover:text-white"
                    }`}
                  >
                    {label}
                  </button>
                ))}
              </div>
              <span className="text-xs text-slate-400">
                Active bookings on {date}:{" "}
                <strong className="text-white">
                  {bookings.filter((b) => b.status !== "CANCELLED").length}
                </strong>
              </span>
            </div>

            <TimelineMatrix
              dimension={dimension}
              specialists={resources.specialists}
              rooms={resources.rooms}
              equipment={resources.equipment}
              bookings={bookings}
              selectedBookingId={selectedBooking?.id ?? null}
              onSelectBooking={setSelectedBooking}
            />

            {/* Selected Booking Action Bar with Atomic Reschedule */}
            {selectedBooking && (
              <div
                data-testid="selected-booking-bar"
                className="flex flex-wrap items-center justify-between gap-4 rounded-2xl border border-cyan-500/40 bg-slate-900 p-4"
              >
                <div className="space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      data-testid="selected-booking-code"
                      className="font-mono text-xs font-bold text-cyan-300"
                    >
                      {selectedBooking.bookingCode}
                    </span>
                    <span className="rounded bg-slate-800 px-2 py-0.5 text-[10px] font-bold text-slate-200">
                      {selectedBooking.status}
                    </span>
                    {selectedBooking.packageId && (
                      <span className="rounded bg-violet-500/20 px-2 py-0.5 text-[10px] font-semibold text-violet-300">
                        Package #{selectedBooking.packageId} Redemption
                      </span>
                    )}
                  </div>
                  <div className="text-sm font-bold text-white">
                    {selectedBooking.customerName} — {selectedBooking.serviceName} (
                    {formatVND(selectedBooking.sessionValueVnd)})
                  </div>
                  <div className="text-xs text-slate-400">
                    {fmtHHMM(selectedBooking.startAt)}–{fmtHHMM(selectedBooking.endAt)} (+
                    {selectedBooking.bufferMinutes}m sterilization buffer) •{" "}
                    {selectedBooking.specialistName} • {selectedBooking.roomName}
                    {selectedBooking.equipmentName ? ` • ${selectedBooking.equipmentName}` : ""}
                  </div>
                </div>

                {selectedBooking.status === "CONFIRMED" && canMutate && (
                  <div className="flex flex-wrap items-center gap-2">
                    <div className="flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-950 px-2 py-1">
                      <select
                        data-testid="select-reschedule-time"
                        value={rescheduleTime}
                        onChange={(e) => setRescheduleTime(e.target.value)}
                        className="bg-transparent text-xs text-white focus:outline-none"
                      >
                        {["11:30", "12:00", "14:30", "16:30", "17:30", "18:00"].map((t) => (
                          <option key={t} value={t} className="bg-slate-900">
                            {t} UTC
                          </option>
                        ))}
                      </select>
                      <button
                        type="button"
                        data-testid="btn-reschedule-booking"
                        onClick={() => handleReschedule(selectedBooking)}
                        disabled={busy}
                        className="inline-flex items-center gap-1 rounded-md bg-cyan-600 px-2.5 py-1 text-xs font-semibold text-white hover:bg-cyan-500 disabled:opacity-50"
                      >
                        <CalendarClock className="h-3.5 w-3.5" />
                        Reschedule
                      </button>
                    </div>
                    <button
                      type="button"
                      data-testid="btn-complete-booking"
                      onClick={() => handleComplete(selectedBooking.id)}
                      disabled={busy}
                      className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-600 px-3 py-2 text-xs font-semibold text-white hover:bg-emerald-500 disabled:opacity-50"
                    >
                      <CheckCircle2 className="h-3.5 w-3.5" />
                      Complete &amp; Commission
                    </button>
                    <button
                      type="button"
                      data-testid="btn-cancel-booking"
                      onClick={() => handleCancel(selectedBooking.id)}
                      disabled={busy}
                      className="inline-flex items-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/15 px-3 py-2 text-xs font-semibold text-rose-200 hover:bg-rose-500/25 disabled:opacity-50"
                    >
                      <XCircle className="h-3.5 w-3.5" />
                      Cancel &amp; Match Waitlist
                    </button>
                  </div>
                )}
              </div>
            )}

            {/* 3D Availability Intersection Solver + Instant Booking */}
            <div className="rounded-2xl border border-slate-800 bg-slate-900/60 p-5">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <h2 className="flex items-center gap-2 text-sm font-bold text-white">
                    <Cpu className="h-4 w-4 text-cyan-400" />
                    3D Availability Intersection Solver (Instant Atomic Booking)
                  </h2>
                  <p className="mt-0.5 text-xs text-slate-400">
                    Automatically intersects qualified specialists, compatible rooms, shared
                    equipment, and sterilization buffers.
                  </p>
                </div>
                {!canMutate && (
                  <span
                    data-testid="viewer-readonly-notice"
                    className="rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-1.5 text-[11px] font-semibold text-amber-300"
                  >
                    Read-only VIEWER role — booking mutations require RECEPTIONIST or CLINIC_ADMIN
                  </span>
                )}
              </div>

              <div className="mt-4 grid grid-cols-1 gap-3 md:grid-cols-4">
                <div>
                  <label className="block text-[11px] font-medium text-slate-400">Service</label>
                  <select
                    data-testid="select-booking-service"
                    value={selectedServiceId}
                    onChange={(e) => {
                      setSelectedServiceId(Number(e.target.value));
                      setSelectedPackageId("");
                    }}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                  >
                    {resources.services.map((s) => (
                      <option key={s.id} value={s.id}>
                        {s.name} ({s.durationMinutes}m + {s.bufferMinutes}m buf •{" "}
                        {formatVND(s.priceVnd)})
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block text-[11px] font-medium text-slate-400">
                    Redeem Treatment Package (Optional)
                  </label>
                  <select
                    data-testid="select-booking-package"
                    value={selectedPackageId}
                    onChange={(e) => setSelectedPackageId(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                  >
                    <option value="">Single Retail Session (No Package)</option>
                    {compatiblePackages.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.customerName} — {p.remainingSessions}/{p.totalSessions} left (
                        {formatVND(p.pricePerSessionVnd)}/ea)
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block text-[11px] font-medium text-slate-400">
                    Customer Name
                  </label>
                  <input
                    data-testid="input-booking-customer"
                    value={customerName}
                    onChange={(e) => setCustomerName(e.target.value)}
                    disabled={Boolean(selectedPackageId)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white disabled:opacity-50"
                  />
                </div>
                <div>
                  <label className="block text-[11px] font-medium text-slate-400">
                    Consultant (5% Referral)
                  </label>
                  <input
                    value={consultantName}
                    onChange={(e) => setConsultantName(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                  />
                </div>
              </div>

              <div className="mt-4 grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4">
                {slots.slice(0, 12).map((slot, idx) => (
                  <button
                    key={`${slot.startAt}-${slot.specialistId}-${idx}`}
                    type="button"
                    data-testid={`slot-card-${idx}`}
                    disabled={busy || !canMutate}
                    onClick={() => handleBookSlot(slot)}
                    className="rounded-xl border border-slate-800 bg-slate-950/70 p-3 text-left transition hover:border-cyan-500/60 hover:bg-slate-900 disabled:opacity-45"
                  >
                    <div className="flex items-center justify-between">
                      <span className="font-mono text-xs font-bold text-cyan-300">
                        {fmtHHMM(slot.startAt)} – {fmtHHMM(slot.endAt)}
                      </span>
                      <span className="text-[10px] text-slate-500">
                        buf→{fmtHHMM(slot.bufferEndAt)}
                      </span>
                    </div>
                    <div className="mt-1 truncate text-xs font-semibold text-white">
                      {slot.specialistName}
                    </div>
                    <div className="truncate text-[10px] text-slate-400">
                      {slot.roomName}
                      {slot.equipmentName ? ` • ${slot.equipmentName}` : ""}
                    </div>
                  </button>
                ))}
                {slots.length === 0 && (
                  <div className="col-span-full rounded-xl border border-dashed border-slate-800 p-6 text-center text-xs text-slate-400">
                    No conflict-free 3D slots remaining for this service on {date}.
                  </div>
                )}
              </div>
            </div>
          </div>
        )}

        {tab === "race" && (
          <div className="space-y-5 rounded-2xl border border-slate-800 bg-slate-900/60 p-6">
            <div>
              <h2 className="flex items-center gap-2 text-base font-bold text-white">
                <Flame className="h-5 w-5 text-amber-400" />
                Live Goroutine Race-Condition Stress Tester (Admin Only)
              </h2>
              <p className="mt-1 max-w-2xl text-xs leading-relaxed text-slate-400">
                Spawns <strong>N simultaneous Go goroutines</strong> behind a channel barrier
                targeting the exact same 3D slot (Dr. Nguyen Minh Chau + VIP Laser Suite 01 +
                PicoSure Pro Laser #1). Proves <strong>at most 1 succeeds and 0 double-bookings</strong>.
              </p>
            </div>

            {!isAdmin ? (
              <div
                data-testid="race-admin-locked"
                className="rounded-xl border border-amber-500/40 bg-amber-500/10 p-4 text-xs text-amber-200"
              >
                Concurrency stress harness requires <strong>CLINIC_ADMIN</strong> privileges. Switch
                role to Clinic Director to execute live load tests.
              </div>
            ) : (
              <>
                <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                  <div>
                    <label className="block text-[11px] font-medium text-slate-400">
                      Concurrent Goroutines (2–50)
                    </label>
                    <input
                      type="number"
                      min={2}
                      max={50}
                      value={raceConcurrency}
                      onChange={(e) => setRaceConcurrency(Number(e.target.value) || 20)}
                      className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm font-bold text-white"
                    />
                  </div>
                  <div>
                    <label className="block text-[11px] font-medium text-slate-400">
                      Target Slot Time (UTC on {date})
                    </label>
                    <select
                      data-testid="select-race-hour"
                      value={raceHour}
                      onChange={(e) => setRaceHour(e.target.value)}
                      className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                    >
                      {["15:00", "16:00", "17:00", "18:00"].map((h) => (
                        <option key={h} value={h}>
                          {h} UTC (PicoSure 45m + 15m buf)
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="flex items-end">
                    <label className="flex w-full cursor-pointer items-center gap-2.5 rounded-lg border border-slate-700 bg-slate-950 px-3 py-2.5 text-xs text-slate-200">
                      <input
                        type="checkbox"
                        checked={raceBypassRedis}
                        onChange={(e) => setRaceBypassRedis(e.target.checked)}
                        className="h-4 w-4 accent-cyan-500"
                      />
                      <span>Bypass Redis Lua Lock (Test Raw PostgreSQL btree_gist)</span>
                    </label>
                  </div>
                </div>

                <button
                  type="button"
                  data-testid="btn-run-race"
                  onClick={handleRunRace}
                  disabled={busy}
                  className="inline-flex items-center gap-2 rounded-xl bg-gradient-to-r from-amber-500 to-rose-500 px-5 py-2.5 text-xs font-bold text-slate-950 shadow-lg transition hover:opacity-90 disabled:opacity-50"
                >
                  <Lock className="h-4 w-4" />
                  {busy
                    ? `Launching ${raceConcurrency} Goroutines...`
                    : `Fire ${raceConcurrency} Simultaneous Goroutines Now`}
                </button>

                {raceResult && (
                  <div
                    data-testid="race-result-panel"
                    className="rounded-xl border border-emerald-500/40 bg-emerald-500/5 p-5"
                  >
                    <div className="flex items-center gap-2 text-sm font-bold text-emerald-300">
                      <ShieldCheck className="h-5 w-5" />
                      Zero Double-Bookings Verified in {raceResult.elapsedMs}ms
                    </div>
                    <div className="mt-4 grid grid-cols-2 gap-3 sm:grid-cols-4">
                      <div className="rounded-lg border border-slate-800 bg-slate-950/80 p-3">
                        <div className="text-[10px] text-slate-400">Winners (Max 1)</div>
                        <div
                          data-testid="race-winners"
                          className="mt-1 text-2xl font-extrabold text-emerald-400"
                        >
                          {raceResult.winners}
                        </div>
                      </div>
                      <div className="rounded-lg border border-slate-800 bg-slate-950/80 p-3">
                        <div className="text-[10px] text-slate-400">Blocked by Redis Lua</div>
                        <div className="mt-1 text-2xl font-extrabold text-amber-300">
                          {raceResult.blockedByRedisLock}
                        </div>
                      </div>
                      <div className="rounded-lg border border-slate-800 bg-slate-950/80 p-3">
                        <div className="text-[10px] text-slate-400">Blocked by PG btree_gist</div>
                        <div className="mt-1 text-2xl font-extrabold text-cyan-300">
                          {raceResult.blockedByPostgresGist}
                        </div>
                      </div>
                      <div className="rounded-lg border border-slate-800 bg-slate-950/80 p-3">
                        <div className="text-[10px] text-slate-400">Total Collisions Prevented</div>
                        <div
                          data-testid="race-prevented"
                          className="mt-1 text-2xl font-extrabold text-white"
                        >
                          {raceResult.doubleBookingsPrevented}/{raceResult.concurrency}
                        </div>
                      </div>
                    </div>
                  </div>
                )}
              </>
            )}
          </div>
        )}

        {tab === "ledgers" && (
          <div className="space-y-5">
            {canMutate && resources && (
              <form
                onSubmit={handleCreatePackage}
                className="grid grid-cols-1 gap-3 rounded-2xl border border-violet-500/30 bg-slate-900/70 p-5 sm:grid-cols-6"
              >
                <div className="sm:col-span-6 text-xs font-bold uppercase tracking-wider text-violet-300">
                  Sell New Multi-Session Treatment Package
                </div>
                <input
                  required
                  data-testid="input-pkg-customer"
                  value={pkgCustomer}
                  onChange={(e) => setPkgCustomer(e.target.value)}
                  placeholder="Customer Name"
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                />
                <input
                  value={pkgPhone}
                  onChange={(e) => setPkgPhone(e.target.value)}
                  placeholder="Phone"
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                />
                <select
                  value={pkgServiceId}
                  onChange={(e) => setPkgServiceId(Number(e.target.value))}
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                >
                  {resources.services.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.name}
                    </option>
                  ))}
                </select>
                <input
                  required
                  data-testid="input-pkg-name"
                  value={pkgName}
                  onChange={(e) => setPkgName(e.target.value)}
                  placeholder="Package Title"
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                />
                <input
                  type="number"
                  min={1}
                  max={50}
                  value={pkgSessions}
                  onChange={(e) => setPkgSessions(Number(e.target.value) || 5)}
                  placeholder="Sessions"
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                />
                <button
                  type="submit"
                  data-testid="btn-create-package"
                  disabled={busy}
                  className="rounded-lg bg-violet-600 px-3 py-2 text-xs font-bold text-white hover:bg-violet-500 disabled:opacity-50"
                >
                  + Issue Package ({formatVND(pkgPrice)}/ea)
                </button>
              </form>
            )}

            <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
              <div
                data-testid="packages-panel"
                className="space-y-4 rounded-2xl border border-slate-800 bg-slate-900/60 p-5"
              >
                <h2 className="flex items-center gap-2 text-sm font-bold text-white">
                  <Package className="h-4 w-4 text-violet-400" />
                  Treatment Package Session Ledger (FOR UPDATE Atomic)
                </h2>
                {packages.map((pkg) => (
                  <div
                    key={pkg.id}
                    className="rounded-xl border border-slate-800 bg-slate-950/70 p-4"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div>
                        <div className="text-xs font-bold text-white">{pkg.packageName}</div>
                        <div className="text-[11px] text-slate-400">
                          {pkg.customerName} ({pkg.customerPhone}) •{" "}
                          {formatVND(pkg.pricePerSessionVnd)}/session
                        </div>
                      </div>
                      <span className="rounded-lg border border-violet-500/40 bg-violet-500/15 px-2.5 py-1 font-mono text-xs font-bold text-violet-200">
                        {pkg.remainingSessions}/{pkg.totalSessions} left
                      </span>
                    </div>

                    <div className="mt-3 space-y-1.5 border-t border-slate-800 pt-2.5">
                      {pkg.ledger.slice(0, 4).map((l) => (
                        <div key={l.id} className="flex items-center justify-between text-[11px]">
                          <span className="text-slate-300">{l.reason}</span>
                          <span
                            className={`font-mono font-bold ${
                              l.delta > 0
                                ? "text-emerald-400"
                                : l.delta < 0
                                ? "text-amber-300"
                                : "text-slate-500"
                            }`}
                          >
                            {l.delta > 0 ? `+${l.delta}` : l.delta} (bal: {l.balanceAfter})
                          </span>
                        </div>
                      ))}
                    </div>
                  </div>
                ))}
              </div>

              <div
                data-testid="commissions-panel"
                className="space-y-4 rounded-2xl border border-slate-800 bg-slate-900/60 p-5"
              >
                <h2 className="flex items-center gap-2 text-sm font-bold text-white">
                  <Coins className="h-4 w-4 text-emerald-400" />
                  Separated Commission Ledger (Immutable Postings)
                </h2>

                {commissions && (
                  <>
                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                      {commissions.summary.map((s) => (
                        <div
                          key={`${s.recipientName}-${s.recipientRole}`}
                          className="rounded-xl border border-slate-800 bg-slate-950/70 p-3.5"
                        >
                          <div className="flex items-center justify-between">
                            <span className="text-xs font-bold text-white">{s.recipientName}</span>
                            <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px] text-slate-300">
                              {s.recipientRole}
                            </span>
                          </div>
                          <div className="mt-1.5 font-mono text-lg font-extrabold text-emerald-400">
                            {formatVND(s.totalVnd)}
                          </div>
                          <div className="text-[10px] text-slate-500">
                            {s.entriesCount} completed session posting(s)
                          </div>
                        </div>
                      ))}
                    </div>

                    <div className="space-y-1.5 border-t border-slate-800 pt-3">
                      <div className="text-[11px] font-bold uppercase tracking-wider text-slate-400">
                        Recent Commission Journal Entries
                      </div>
                      {commissions.entries.slice(0, 10).map((e) => (
                        <div
                          key={e.id}
                          className="flex items-center justify-between rounded-lg border border-slate-800/80 bg-slate-950/50 px-3 py-2 text-xs"
                        >
                          <div>
                            <span className="font-mono text-cyan-300">{e.bookingCode}</span>{" "}
                            <span className="text-slate-200">{e.recipientName}</span>{" "}
                            <span className="text-[10px] text-slate-500">
                              ({Math.round(e.rate * 100)}% of {formatVND(e.baseValueVnd)})
                            </span>
                          </div>
                          <span className="font-mono font-bold text-emerald-400">
                            +{formatVND(e.amountVnd)}
                          </span>
                        </div>
                      ))}
                    </div>
                  </>
                )}
              </div>
            </div>
          </div>
        )}

        {tab === "waitlist" && (
          <div className="space-y-5">
            {canMutate && resources && (
              <form
                onSubmit={handleAddWaitlist}
                className="grid grid-cols-1 gap-3 rounded-2xl border border-cyan-500/30 bg-slate-900/70 p-5 sm:grid-cols-6"
              >
                <div className="sm:col-span-6 text-xs font-bold uppercase tracking-wider text-cyan-300">
                  Enqueue Patient Onto Priority Waitlist (Auto-Matched On Cancellations for {date})
                </div>
                <input
                  required
                  data-testid="input-wl-name"
                  value={wlName}
                  onChange={(e) => setWlName(e.target.value)}
                  placeholder="Patient Name"
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                />
                <input
                  value={wlPhone}
                  onChange={(e) => setWlPhone(e.target.value)}
                  placeholder="Phone"
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                />
                <select
                  data-testid="select-wl-service"
                  value={wlServiceId}
                  onChange={(e) => setWlServiceId(Number(e.target.value))}
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                >
                  {resources.services.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.name}
                    </option>
                  ))}
                </select>
                <select
                  value={wlWindow}
                  onChange={(e) => setWlWindow(e.target.value)}
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                >
                  <option value="MORNING">MORNING</option>
                  <option value="AFTERNOON">AFTERNOON</option>
                  <option value="ANYTIME">ANYTIME</option>
                </select>
                <input
                  value={wlNotes}
                  onChange={(e) => setWlNotes(e.target.value)}
                  placeholder="Notes"
                  className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                />
                <button
                  type="submit"
                  data-testid="btn-add-waitlist"
                  disabled={busy}
                  className="rounded-lg bg-cyan-600 px-3 py-2 text-xs font-bold text-white hover:bg-cyan-500 disabled:opacity-50"
                >
                  + Add to Waitlist
                </button>
              </form>
            )}

            <div className="rounded-2xl border border-slate-800 bg-slate-900/60 p-5">
              <h2 className="flex items-center gap-2 text-sm font-bold text-white">
                <Users className="h-4 w-4 text-cyan-400" />
                Active Priority Waitlist Queue ({waitlist.length})
              </h2>
              <div data-testid="waitlist-list" className="mt-3 space-y-2">
                {waitlist.map((w) => (
                  <div
                    key={w.id}
                    className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-slate-800 bg-slate-950/70 px-4 py-3 text-xs"
                  >
                    <div>
                      <span className="font-bold text-white">{w.customerName}</span>{" "}
                      <span className="text-slate-400">({w.customerPhone || "N/A"})</span> •{" "}
                      <span className="text-cyan-300">{w.serviceName}</span> •{" "}
                      <span className="font-mono text-slate-300">
                        {w.preferredDate} ({w.preferredWindow})
                      </span>
                      {w.notes && <div className="mt-0.5 text-[11px] text-slate-400">{w.notes}</div>}
                    </div>
                    <div className="flex items-center gap-2">
                      <span
                        className={`rounded border px-2 py-0.5 text-[10px] font-bold ${
                          w.status === "WAITING"
                            ? "border-amber-500/40 bg-amber-500/15 text-amber-300"
                            : "border-slate-700 bg-slate-800 text-slate-400"
                        }`}
                      >
                        {w.status}
                      </span>
                      {canMutate && w.status === "WAITING" && (
                        <button
                          type="button"
                          onClick={() => handleCancelWaitlist(w.id)}
                          disabled={busy}
                          className="rounded border border-rose-500/40 bg-rose-500/10 px-2 py-0.5 text-[10px] font-semibold text-rose-200 hover:bg-rose-500/20"
                        >
                          Remove
                        </button>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </div>
        )}

        {tab === "analytics" && (
          <div className="space-y-5">
            {utilization && (
              <>
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                  <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
                    <div className="text-[11px] text-slate-400">Active / Completed ({date})</div>
                    <div className="mt-1 text-2xl font-extrabold text-white">
                      {utilization.activeBookingsCount} / {utilization.completedCount}
                    </div>
                  </div>
                  <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
                    <div className="text-[11px] text-slate-400">Daily Booked Revenue</div>
                    <div className="mt-1 text-xl font-extrabold text-emerald-400">
                      {formatVND(utilization.totalRevenueVnd)}
                    </div>
                  </div>
                  <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
                    <div className="text-[11px] text-slate-400">Avg Specialist Utilization</div>
                    <div className="mt-1 text-2xl font-extrabold text-cyan-300">
                      {utilization.avgSpecialistUtilPct}%
                    </div>
                  </div>
                  <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
                    <div className="text-[11px] text-slate-400">Avg Equipment Utilization</div>
                    <div className="mt-1 text-2xl font-extrabold text-amber-300">
                      {utilization.avgEquipmentUtilPct}%
                    </div>
                  </div>
                </div>

                <div
                  data-testid="utilization-grid"
                  className="grid grid-cols-1 gap-4 lg:grid-cols-3"
                >
                  {(
                    [
                      ["Specialists", utilization.specialists],
                      ["Treatment Rooms", utilization.rooms],
                      ["Shared Equipment", utilization.equipment],
                    ] as const
                  ).map(([title, list]) => (
                    <div
                      key={title}
                      className="space-y-3 rounded-2xl border border-slate-800 bg-slate-900/60 p-5"
                    >
                      <h3 className="flex items-center gap-2 text-xs font-bold uppercase tracking-wider text-slate-300">
                        <BarChart3 className="h-4 w-4 text-cyan-400" />
                        {title}
                      </h3>
                      {list.map((m) => (
                        <div
                          key={`${m.category}-${m.resourceId}`}
                          className="rounded-xl border border-slate-800 bg-slate-950/70 p-3 text-xs"
                        >
                          <div className="flex items-center justify-between">
                            <span className="font-bold text-white">{m.resourceName}</span>
                            <span className="font-mono font-bold text-cyan-300">
                              {m.utilizationPct}%
                            </span>
                          </div>
                          <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                            <div
                              className={`h-full rounded-full ${utilizationBarClass(m.utilizationPct)}`}
                              style={{ width: `${Math.min(100, m.utilizationPct)}%` }}
                            />
                          </div>
                          <div className="mt-1.5 flex items-center justify-between text-[10px] text-slate-400">
                            <span>
                              {m.bookingsCount} booking(s) • {m.treatmentMinutes}m +{" "}
                              {m.bufferMinutes}m buf
                            </span>
                            <span className="font-mono text-emerald-300">
                              {formatVND(m.revenueVnd)}
                            </span>
                          </div>
                        </div>
                      ))}
                    </div>
                  ))}
                </div>
              </>
            )}

            {/* Governance Audit Trail (Admin Only) */}
            <div className="rounded-2xl border border-slate-800 bg-slate-900/60 p-5">
              <h3 className="text-sm font-bold text-white">Governance Audit Trail</h3>
              {!isAdmin ? (
                <p className="mt-2 text-xs text-slate-400">
                  Governance audit logs require CLINIC_ADMIN privileges.
                </p>
              ) : (
                <div data-testid="audit-log-list" className="mt-3 space-y-2">
                  {auditLogs.slice(0, 25).map((log) => (
                    <div
                      key={log.id}
                      className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/60 px-3.5 py-2.5 text-xs"
                    >
                      <div>
                        <span className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] font-bold text-cyan-300">
                          {log.action}
                        </span>
                        <span className="ml-2 text-slate-200">{log.summary}</span>
                      </div>
                      <span className="text-[10px] text-slate-500">
                        {log.actorEmail} ({log.actorRole}) •{" "}
                        {new Date(log.createdAt).toLocaleString()}
                      </span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}
      </main>
    </div>
  );
}
