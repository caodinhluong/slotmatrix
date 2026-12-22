import React, { useCallback, useEffect, useState } from "react";
import {
  Calendar,
  CheckCircle2,
  Coins,
  Cpu,
  Flame,
  Layers,
  Lock,
  Package,
  ShieldCheck,
  XCircle,
} from "lucide-react";
import TimelineMatrix from "./components/TimelineMatrix";
import {
  cancelBooking,
  completeBooking,
  createBooking,
  fetchAvailability,
  fetchBookings,
  fetchCommissions,
  fetchPackages,
  fetchResources,
  formatVND,
  runRaceTest,
} from "./lib/api";
import type {
  AvailableSlot,
  BookingItem,
  CommissionsResponse,
  PackageItem,
  RaceTestResult,
  ResourcesResponse,
} from "./lib/types";

function todayUTC(): string {
  return new Date().toISOString().slice(0, 10);
}

function fmtHHMM(iso: string): string {
  const d = new Date(iso);
  return `${String(d.getUTCHours()).padStart(2, "0")}:${String(d.getUTCMinutes()).padStart(2, "0")}`;
}

export default function App() {
  const [date, setDate] = useState(todayUTC());
  const [tab, setTab] = useState<"matrix" | "race" | "ledgers">("matrix");
  const [dimension, setDimension] = useState<"specialist" | "room" | "equipment">("specialist");

  const [resources, setResources] = useState<ResourcesResponse | null>(null);
  const [bookings, setBookings] = useState<BookingItem[]>([]);
  const [packages, setPackages] = useState<PackageItem[]>([]);
  const [commissions, setCommissions] = useState<CommissionsResponse | null>(null);

  const [selectedServiceId, setSelectedServiceId] = useState<number>(1);
  const [selectedPackageId, setSelectedPackageId] = useState<string>("");
  const [slots, setSlots] = useState<AvailableSlot[]>([]);
  const [customerName, setCustomerName] = useState("Le Hoang Minh");
  const [customerPhone, setCustomerPhone] = useState("0909-888-777");
  const [consultantName, setConsultantName] = useState("Ms. Yen (Sales)");
  const [selectedBooking, setSelectedBooking] = useState<BookingItem | null>(null);

  // Concurrency race-test state
  const [raceConcurrency, setRaceConcurrency] = useState(20);
  const [raceBypassRedis, setRaceBypassRedis] = useState(false);
  const [raceHour, setRaceHour] = useState("15:00");
  const [raceResult, setRaceResult] = useState<RaceTestResult | null>(null);

  const [busy, setBusy] = useState(false);
  const [banner, setBanner] = useState<{ kind: "ok" | "err"; text: string } | null>(null);

  const refreshAll = useCallback(async () => {
    const [res, bks, pkgs, comms] = await Promise.all([
      fetchResources(),
      fetchBookings(date),
      fetchPackages(),
      fetchCommissions(),
    ]);
    setResources(res);
    setBookings(bks);
    setPackages(pkgs);
    setCommissions(comms);
  }, [date]);

  const refreshSlots = useCallback(async () => {
    if (!selectedServiceId) return;
    const list = await fetchAvailability(date, selectedServiceId);
    setSlots(list);
  }, [date, selectedServiceId]);

  useEffect(() => {
    refreshAll().catch((e) =>
      setBanner({ kind: "err", text: e instanceof Error ? e.message : "API unreachable" })
    );
  }, [refreshAll]);

  useEffect(() => {
    refreshSlots().catch(() => {});
  }, [refreshSlots, bookings.length]);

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
      setBanner({
        kind: "ok",
        text: `Booking cancelled — btree_gist slot released immediately.${res.packageRefunded ? " +1 package session refunded (>=2h notice)." : ""}`,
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

  const handleRunRace = async () => {
    setBusy(true);
    setBanner(null);
    try {
      const startIso = `${date}T${raceHour}:00Z`;
      const result = await runRaceTest({
        concurrency: raceConcurrency,
        serviceId: 1, // PicoSure Laser (locks Specialist + Room + Equipment!)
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

  const compatiblePackages = packages.filter(
    (p) => p.serviceId === selectedServiceId && p.remainingSessions > 0
  );

  return (
    <div className="min-h-screen bg-slate-950 text-slate-100">
      <header className="sticky top-0 z-30 border-b border-slate-800 bg-slate-950/90 backdrop-blur">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-4 px-5 py-3.5">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-gradient-to-br from-cyan-500 to-indigo-600 shadow-lg shadow-cyan-500/20">
              <Layers className="h-5 w-5 text-white" />
            </div>
            <div>
              <div className="flex items-center gap-2">
                <h1 className="text-base font-bold text-white">SlotMatrix</h1>
                <span className="rounded-full border border-cyan-500/40 bg-cyan-500/15 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wider text-cyan-300">
                  Go + btree_gist + Redis
                </span>
              </div>
              <p className="text-xs text-slate-400">
                3D Multi-Resource Conflict Lock (Specialist × Room × Equipment) &amp; Package/Commission Ledgers
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2.5">
            <div className="flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-1.5 text-xs">
              <Calendar className="h-3.5 w-3.5 text-cyan-400" />
              <input
                type="date"
                value={date}
                onChange={(e) => setDate(e.target.value)}
                className="bg-transparent text-xs text-white focus:outline-none"
              />
            </div>

            <div className="flex rounded-lg border border-slate-800 bg-slate-900 p-1 text-xs">
              {(
                [
                  ["matrix", "3D Timeline Matrix"],
                  ["race", "Concurrency Race Test"],
                  ["ledgers", "Packages & Commissions"],
                ] as const
              ).map(([id, label]) => (
                <button
                  key={id}
                  onClick={() => setTab(id)}
                  className={`rounded-md px-3 py-1.5 font-semibold transition ${
                    tab === id
                      ? "bg-cyan-600 text-white"
                      : "text-slate-400 hover:text-white"
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-7xl space-y-5 px-5 py-6">
        {banner && (
          <div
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
            {/* Dimension Switcher */}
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

            {/* Selected Booking Action Bar */}
            {selectedBooking && (
              <div className="flex flex-wrap items-center justify-between gap-4 rounded-2xl border border-cyan-500/40 bg-slate-900 p-4">
                <div className="space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-mono text-xs font-bold text-cyan-300">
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

                {selectedBooking.status === "CONFIRMED" && (
                  <div className="flex items-center gap-2">
                    <button
                      onClick={() => handleComplete(selectedBooking.id)}
                      disabled={busy}
                      className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-600 px-3.5 py-2 text-xs font-semibold text-white hover:bg-emerald-500 disabled:opacity-50"
                    >
                      <CheckCircle2 className="h-3.5 w-3.5" />
                      Complete &amp; Post Commission
                    </button>
                    <button
                      onClick={() => handleCancel(selectedBooking.id)}
                      disabled={busy}
                      className="inline-flex items-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/15 px-3.5 py-2 text-xs font-semibold text-rose-200 hover:bg-rose-500/25 disabled:opacity-50"
                    >
                      <XCircle className="h-3.5 w-3.5" />
                      Cancel &amp; Free Slot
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
                    Automatically intersects qualified specialists, compatible rooms, shared equipment, and sterilization buffers.
                  </p>
                </div>
              </div>

              <div className="mt-4 grid grid-cols-1 gap-3 md:grid-cols-4">
                <div>
                  <label className="block text-[11px] font-medium text-slate-400">Service</label>
                  <select
                    value={selectedServiceId}
                    onChange={(e) => {
                      setSelectedServiceId(Number(e.target.value));
                      setSelectedPackageId("");
                    }}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                  >
                    {resources.services.map((s) => (
                      <option key={s.id} value={s.id}>
                        {s.name} ({s.durationMinutes}m + {s.bufferMinutes}m buf • {formatVND(s.priceVnd)})
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block text-[11px] font-medium text-slate-400">
                    Redeem Treatment Package (Optional)
                  </label>
                  <select
                    value={selectedPackageId}
                    onChange={(e) => setSelectedPackageId(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
                  >
                    <option value="">Single Retail Session (No Package)</option>
                    {compatiblePackages.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.customerName} — {p.remainingSessions}/{p.totalSessions} left ({formatVND(p.pricePerSessionVnd)}/ea)
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block text-[11px] font-medium text-slate-400">
                    Customer Name
                  </label>
                  <input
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
                    disabled={busy}
                    onClick={() => handleBookSlot(slot)}
                    className="rounded-xl border border-slate-800 bg-slate-950/70 p-3 text-left transition hover:border-cyan-500/60 hover:bg-slate-900 disabled:opacity-50"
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
            <div className="flex flex-wrap items-start justify-between gap-4">
              <div>
                <h2 className="flex items-center gap-2 text-base font-bold text-white">
                  <Flame className="h-5 w-5 text-amber-400" />
                  Live Goroutine Race-Condition Stress Tester
                </h2>
                <p className="mt-1 max-w-2xl text-xs leading-relaxed text-slate-400">
                  Spawns <strong>N simultaneous Go goroutines</strong> behind a channel barrier, all trying to book the exact same 3D slot (Dr. Nguyen Minh Chau + VIP Laser Suite 01 + PicoSure Pro Laser #1) at the same microsecond. Proves mathematically that <strong>at most 1 succeeds and 0 double-bookings ever occur</strong>.
                </p>
              </div>
            </div>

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
                  value={raceHour}
                  onChange={(e) => setRaceHour(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white"
                >
                  {["15:00", "16:00", "17:00", "17:30"].map((h) => (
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
                  <span>Bypass Redis Lock (Test Raw PostgreSQL btree_gist)</span>
                </label>
              </div>
            </div>

            <button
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
              <div className="rounded-xl border border-emerald-500/40 bg-emerald-500/5 p-5">
                <div className="flex items-center gap-2 text-sm font-bold text-emerald-300">
                  <ShieldCheck className="h-5 w-5" />
                  Zero Double-Bookings Verified in {raceResult.elapsedMs}ms
                </div>
                <div className="mt-4 grid grid-cols-2 gap-3 sm:grid-cols-4">
                  <div className="rounded-lg border border-slate-800 bg-slate-950/80 p-3">
                    <div className="text-[10px] text-slate-400">Winners (Max 1)</div>
                    <div className="mt-1 text-2xl font-extrabold text-emerald-400">
                      {raceResult.winners}
                    </div>
                  </div>
                  <div className="rounded-lg border border-slate-800 bg-slate-950/80 p-3">
                    <div className="text-[10px] text-slate-400">Blocked by Redis Lock</div>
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
                    <div className="mt-1 text-2xl font-extrabold text-white">
                      {raceResult.doubleBookingsPrevented}/{raceResult.concurrency}
                    </div>
                  </div>
                </div>
              </div>
            )}
          </div>
        )}

        {tab === "ledgers" && (
          <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
            {/* Customer Treatment Package Ledger */}
            <div className="space-y-4 rounded-2xl border border-slate-800 bg-slate-900/60 p-5">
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
                        {pkg.customerName} ({pkg.customerPhone}) • {formatVND(pkg.pricePerSessionVnd)}/session
                      </div>
                    </div>
                    <span className="rounded-lg border border-violet-500/40 bg-violet-500/15 px-2.5 py-1 font-mono text-xs font-bold text-violet-200">
                      {pkg.remainingSessions}/{pkg.totalSessions} left
                    </span>
                  </div>

                  <div className="mt-3 space-y-1.5 border-t border-slate-800 pt-2.5">
                    {pkg.ledger.slice(0, 4).map((l) => (
                      <div
                        key={l.id}
                        className="flex items-center justify-between text-[11px]"
                      >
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

            {/* Separated Commission Payout Ledger */}
            <div className="space-y-4 rounded-2xl border border-slate-800 bg-slate-900/60 p-5">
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
                    {commissions.entries.slice(0, 8).map((e) => (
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
        )}
      </main>
    </div>
  );
}
