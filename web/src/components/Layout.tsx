import type { ReactNode } from "react";
import { NavLink } from "react-router";
import { History, Leaf, LogOut, Shell, SlidersHorizontal, Sun } from "lucide-react";
import { useUser } from "../user";

const nav = [
  { to: "/", label: "This weekend", icon: Sun },
  { to: "/settings", label: "Settings", icon: SlidersHorizontal },
  { to: "/history", label: "History", icon: History },
];

const tips = [
  "Tide often decides the window. Widen it a little if your days keep missing.",
  "Light morning wind usually means smooth, glassy faces.",
  "Compare the forecast with what you see at the beach a few times, then tune your ranges.",
  "One good window is enough for a good weekend.",
  "A report only changes when the forecast does. No news is good news.",
];

export function Layout({ children }: { children: ReactNode }) {
  const { me, signOut } = useUser();
  const tip = tips[Math.floor(Date.now() / 86_400_000) % tips.length]; // one tip per day

  return (
    <div className="min-h-screen md:flex">
      <aside className="z-10 flex items-center gap-3 bg-forest px-4 py-3 text-cream md:fixed md:inset-y-0 md:w-64 md:flex-col md:items-stretch md:gap-6 md:px-5 md:py-6">
        <div className="hidden flex-col items-center md:flex">
          <Leaf className="mb-1 size-5 text-sage" />
          <div className="w-full rounded-2xl border-2 border-wood-deep bg-wood px-4 py-3 text-center shadow-[inset_0_0_0_3px_rgb(255_255_255/0.08)]">
            <p className="font-serif text-2xl font-semibold tracking-wide text-cream">SwellWatch</p>
            <p className="text-xs text-cream/80">calm weekends, good waves</p>
          </div>
        </div>
        <p className="font-serif text-lg font-semibold md:hidden">SwellWatch</p>

        <nav className="ml-auto flex gap-1 md:ml-0 md:flex-col md:gap-2">
          {nav.map(({ to, label, icon: Icon }) => (
            <NavLink
              key={to}
              to={to}
              end={to === "/"}
              className={({ isActive }) =>
                `flex items-center gap-3 rounded-2xl px-3 py-2 transition md:px-4 md:py-3 ${
                  isActive ? "bg-card font-semibold text-forest-deep shadow-sm" : "text-cream/90 hover:bg-white/10"
                }`
              }
            >
              <Icon className="size-5" />
              <span className="hidden sm:inline">{label}</span>
            </NavLink>
          ))}
        </nav>

        <div className="mt-auto hidden md:block">
          <div className="rounded-2xl border border-white/10 bg-forest-deep/60 p-4 text-sm">
            <p className="mb-2 flex items-center gap-2 font-serif text-base text-cream">
              <Shell className="size-4 text-sage" /> Tip of the day
            </p>
            <p className="leading-relaxed text-cream/80">{tip}</p>
          </div>
          <div className="mt-4 flex items-center justify-between px-1 text-sm text-cream/80">
            <span className="min-w-0 truncate" title={me?.email}>
              Signed in as <span className="font-semibold text-cream">{me?.name}</span>
            </span>
            <button onClick={signOut} className="rounded-lg p-1.5 hover:bg-white/10" title="Sign out" aria-label="Sign out">
              <LogOut className="size-4" />
            </button>
          </div>
        </div>
      </aside>

      <main className="min-w-0 flex-1 md:ml-64">{children}</main>
    </div>
  );
}
