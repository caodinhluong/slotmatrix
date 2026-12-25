import React, { useState } from "react";
import { Layers } from "lucide-react";
import { loginWithPassword } from "../lib/api";
import type { AuthSession } from "../lib/types";

interface AuthGateProps {
  onAuthenticated: (session: AuthSession) => void;
}

const DEMO_ACCOUNTS = [
  {
    testId: "demo-login-admin",
    label: "Clinic Director",
    role: "CLINIC_ADMIN",
    email: "admin@slotmatrix.dev",
    pass: "Admin@2026",
    desc: "Full access: bookings, atomic reschedule, race stress harness, utilization analytics & audit trail.",
  },
  {
    testId: "demo-login-desk",
    label: "Front Desk Receptionist",
    role: "RECEPTIONIST",
    email: "desk@slotmatrix.dev",
    pass: "Desk@2026",
    desc: "Day-to-day ops: book 3D slots, reschedule, complete/cancel, sell packages & manage waitlist.",
  },
  {
    testId: "demo-login-viewer",
    label: "Finance Auditor",
    role: "VIEWER",
    email: "viewer@slotmatrix.dev",
    pass: "Viewer@2026",
    desc: "Read-only visibility: inspect 3D matrix, commission ledgers, utilization heatmaps & CSV exports.",
  },
];

export default function AuthGate({ onAuthenticated }: AuthGateProps) {
  const [email, setEmail] = useState("admin@slotmatrix.dev");
  const [password, setPassword] = useState("Admin@2026");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const signIn = async (targetEmail: string, targetPass: string) => {
    setBusy(true);
    setError(null);
    try {
      const session = await loginWithPassword(targetEmail, targetPass);
      onAuthenticated(session);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Authentication failed");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex min-h-screen items-center justify-center bg-slate-950 px-4 py-10 text-slate-100">
      <div className="w-full max-w-2xl space-y-6 rounded-2xl border border-slate-800 bg-slate-900/80 p-7 shadow-2xl">
        <div className="flex items-center gap-3">
          <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-gradient-to-br from-cyan-500 to-indigo-600 shadow-lg shadow-cyan-500/20">
            <Layers className="h-6 w-6 text-white" />
          </div>
          <div>
            <div className="flex items-center gap-2">
              <h1 className="text-xl font-bold text-white">SlotMatrix v2.0</h1>
              <span className="rounded-full border border-cyan-500/40 bg-cyan-500/15 px-2.5 py-0.5 text-[10px] font-bold uppercase tracking-wider text-cyan-300">
                Go + btree_gist + Redis Lua
              </span>
            </div>
            <p className="text-xs text-slate-400">
              3D Multi-Resource Clinic Scheduling Engine • 3-Tier RBAC • Live Multi-Desk SSE
            </p>
          </div>
        </div>

        {error && (
          <div
            data-testid="auth-error"
            className="rounded-xl border border-rose-500/40 bg-rose-500/10 px-4 py-3 text-xs font-medium text-rose-200"
          >
            {error}
          </div>
        )}

        <div>
          <div className="mb-2 text-[11px] font-bold uppercase tracking-wider text-slate-400">
            1-Click Demo Clinic Roles
          </div>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            {DEMO_ACCOUNTS.map((acc) => (
              <button
                key={acc.email}
                type="button"
                data-testid={acc.testId}
                disabled={busy}
                onClick={() => signIn(acc.email, acc.pass)}
                className="flex flex-col justify-between rounded-xl border border-slate-700 bg-slate-950/70 p-3.5 text-left transition hover:border-cyan-500/70 hover:bg-slate-900 disabled:opacity-50"
              >
                <div>
                  <div className="text-xs font-bold text-cyan-300">{acc.label}</div>
                  <div className="mt-0.5 font-mono text-[10px] text-slate-500">{acc.role}</div>
                  <p className="mt-2 text-[11px] leading-relaxed text-slate-400">{acc.desc}</p>
                </div>
                <div className="mt-3 text-[11px] font-semibold text-cyan-400">Sign in →</div>
              </button>
            ))}
          </div>
        </div>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            signIn(email, password);
          }}
          className="space-y-3 border-t border-slate-800 pt-5"
        >
          <div className="text-[11px] font-bold uppercase tracking-wider text-slate-400">
            Or Sign In With Credentials
          </div>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="block text-[11px] text-slate-400" htmlFor="login-email">
                Email
              </label>
              <input
                id="login-email"
                type="email"
                required
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
              />
            </div>
            <div>
              <label className="block text-[11px] text-slate-400" htmlFor="login-pass">
                Password
              </label>
              <input
                id="login-pass"
                type="password"
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white"
              />
            </div>
          </div>
          <button
            type="submit"
            disabled={busy}
            data-testid="login-submit"
            className="w-full rounded-xl bg-cyan-600 py-2.5 text-xs font-bold text-white transition hover:bg-cyan-500 disabled:opacity-50"
          >
            {busy ? "Authenticating..." : "Sign In to SlotMatrix Console"}
          </button>
        </form>
      </div>
    </div>
  );
}
