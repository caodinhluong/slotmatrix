import React from "react";
import type { BookingItem, Equipment, Room, Specialist } from "../lib/types";

interface TimelineMatrixProps {
  dimension: "specialist" | "room" | "equipment";
  specialists: Specialist[];
  rooms: Room[];
  equipment: Equipment[];
  bookings: BookingItem[];
  selectedBookingId: number | null;
  onSelectBooking: (b: BookingItem) => void;
}

const START_HOUR = 9;
const END_HOUR = 19;
const TOTAL_MINUTES = (END_HOUR - START_HOUR) * 60; // 600 min
const HOURS = Array.from({ length: END_HOUR - START_HOUR + 1 }, (_, i) => START_HOUR + i);

function utcMinutesSinceDayStart(iso: string): number {
  const d = new Date(iso);
  return d.getUTCHours() * 60 + d.getUTCMinutes() - START_HOUR * 60;
}

function fmtHHMM(iso: string): string {
  const d = new Date(iso);
  return `${String(d.getUTCHours()).padStart(2, "0")}:${String(d.getUTCMinutes()).padStart(2, "0")}`;
}

export default function TimelineMatrix({
  dimension,
  specialists,
  rooms,
  equipment,
  bookings,
  selectedBookingId,
  onSelectBooking,
}: TimelineMatrixProps) {
  const activeBookings = bookings.filter((b) => b.status !== "CANCELLED");

  const lanes =
    dimension === "specialist"
      ? specialists.map((s) => ({
          id: s.id,
          label: s.name,
          sub: `${s.title} • ${s.skillTags.join(", ")}`,
          accent: s.colorHex,
          items: activeBookings.filter((b) => b.specialistId === s.id),
        }))
      : dimension === "room"
      ? rooms.map((r) => ({
          id: r.id,
          label: r.name,
          sub: `${r.roomType} • ${r.floor}`,
          accent: "#0ea5e9",
          items: activeBookings.filter((b) => b.roomId === r.id),
        }))
      : equipment.map((e) => ({
          id: e.id,
          label: e.name,
          sub: `${e.equipmentType} • ${e.serialCode}`,
          accent: "#f59e0b",
          items: activeBookings.filter((b) => b.equipmentId === e.id),
        }));

  return (
    <div className="overflow-x-auto rounded-2xl border border-slate-800 bg-slate-900/60">
      <div className="min-w-[820px]">
        {/* Hour Axis Header */}
        <div className="grid grid-cols-12 border-b border-slate-800 bg-slate-950/70">
          <div className="col-span-3 border-r border-slate-800 px-4 py-3 text-[11px] font-bold uppercase tracking-wider text-slate-400">
            {dimension === "specialist"
              ? "Specialist Swimlanes"
              : dimension === "room"
              ? "Treatment Room Swimlanes"
              : "Shared Medical Equipment"}
          </div>
          <div className="relative col-span-9 h-10">
            {HOURS.slice(0, -1).map((hr, idx) => (
              <div
                key={hr}
                style={{ left: `${(idx / (HOURS.length - 1)) * 100}%` }}
                className="absolute top-0 bottom-0 border-l border-slate-800/80 pl-1.5 pt-2.5 font-mono text-[10px] text-slate-400"
              >
                {String(hr).padStart(2, "0")}:00
              </div>
            ))}
          </div>
        </div>

        {/* Resource Lanes */}
        <div className="divide-y divide-slate-800/80">
          {lanes.map((lane) => (
            <div key={lane.id} className="grid grid-cols-12 items-stretch">
              <div className="col-span-3 border-r border-slate-800 px-4 py-4">
                <div className="flex items-center gap-2">
                  <span
                    className="h-2.5 w-2.5 shrink-0 rounded-full"
                    style={{ backgroundColor: lane.accent }}
                  />
                  <span className="truncate text-xs font-bold text-white">{lane.label}</span>
                </div>
                <div className="mt-0.5 truncate pl-4 text-[10px] text-slate-400">{lane.sub}</div>
              </div>

              <div className="relative col-span-9 min-h-[72px] bg-slate-950/30">
                {/* Vertical hour guide lines */}
                {HOURS.slice(0, -1).map((hr, idx) => (
                  <div
                    key={hr}
                    style={{ left: `${(idx / (HOURS.length - 1)) * 100}%` }}
                    className="pointer-events-none absolute top-0 bottom-0 border-l border-slate-800/40"
                  />
                ))}

                {/* Booking + Turnover Buffer Blocks */}
                {lane.items.map((b) => {
                  const startM = Math.max(0, utcMinutesSinceDayStart(b.startAt));
                  const endM = Math.min(TOTAL_MINUTES, utcMinutesSinceDayStart(b.endAt));
                  const bufEndM = Math.min(TOTAL_MINUTES, utcMinutesSinceDayStart(b.bufferEndAt));

                  const leftPct = (startM / TOTAL_MINUTES) * 100;
                  const treatWidthPct = Math.max(2, ((endM - startM) / TOTAL_MINUTES) * 100);
                  const bufWidthPct = Math.max(0, ((bufEndM - endM) / TOTAL_MINUTES) * 100);
                  const selected = b.id === selectedBookingId;

                  return (
                    <React.Fragment key={b.id}>
                      <button
                        type="button"
                        data-testid={`booking-block-${b.bookingCode}`}
                        onClick={() => onSelectBooking(b)}
                        style={{
                          left: `${leftPct}%`,
                          width: `${treatWidthPct}%`,
                          borderColor: b.specialistColor,
                        }}
                        className={`absolute top-2 bottom-2 z-10 overflow-hidden rounded-l-lg border-l-4 px-2 py-1 text-left transition ${
                          b.status === "COMPLETED"
                            ? "bg-emerald-500/20 text-emerald-100"
                            : "bg-indigo-500/25 text-white hover:bg-indigo-500/35"
                        } ${selected ? "ring-2 ring-cyan-400" : ""}`}
                        title={`${b.bookingCode}: ${b.customerName} (${fmtHHMM(b.startAt)}-${fmtHHMM(b.endAt)} + ${b.bufferMinutes}m sterilization buffer)`}
                      >
                        <div className="truncate text-[10px] font-bold">
                          {fmtHHMM(b.startAt)} {b.customerName}
                        </div>
                        <div className="truncate text-[9px] text-slate-300">{b.serviceName}</div>
                        <div className="truncate text-[9px] text-slate-400">
                          {dimension === "specialist"
                            ? `${b.roomName}${b.equipmentName ? ` • ${b.equipmentName}` : ""}`
                            : `${b.specialistName}${b.equipmentName ? ` • ${b.equipmentName}` : ""}`}
                        </div>
                      </button>

                      {bufWidthPct > 0 && (
                        <div
                          style={{
                            left: `${leftPct + treatWidthPct}%`,
                            width: `${bufWidthPct}%`,
                          }}
                          title={`Mandatory ${b.bufferMinutes}m sterilization/turnover buffer locked by PostgreSQL btree_gist`}
                          className="buffer-hatch pointer-events-none absolute top-2 bottom-2 rounded-r-lg border border-l-0 border-slate-700/70"
                        />
                      )}
                    </React.Fragment>
                  );
                })}
              </div>
            </div>
          ))}
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-slate-800 bg-slate-950/60 px-4 py-2 text-[11px] text-slate-400">
        <div className="flex items-center gap-4">
          <span className="inline-flex items-center gap-1.5">
            <span className="h-2.5 w-4 rounded bg-indigo-500/40 border-l-2 border-indigo-400" />
            Confirmed Treatment
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span className="h-2.5 w-4 rounded bg-emerald-500/30 border-l-2 border-emerald-400" />
            Completed (Commission Posted)
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span className="buffer-hatch h-2.5 w-4 rounded border border-slate-700" />
            Turnover / Sterilization Buffer (Locked in <code>occupied_range</code>)
          </span>
        </div>
        <span className="font-mono text-[10px] text-cyan-400">
          PostgreSQL btree_gist 3D Exclusion Active
        </span>
      </div>
    </div>
  );
}
