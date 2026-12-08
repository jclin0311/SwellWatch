import { Leaf } from "lucide-react";
import { Scenery } from "../components/Scenery";
import { signInURL } from "../api";

// What went wrong, keyed by the signin_error surfalert sends the browser back with.
const problems: Record<string, string> = {
  cancelled: "Sign-in was cancelled.",
  expired: "Sign-in took too long, or this browser blocked its cookie. Please try again.",
  failed: "Sign-in did not go through. Please try again.",
  unverified_email: "Your Google account's email address is not verified yet.",
  not_allowed: "This SwellWatch is invite-only, and your Google account is not on the list.",
  not_configured:
    "Google sign-in is not set up on this server yet: set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET for surfalert.",
};

export function Welcome() {
  const code = new URLSearchParams(window.location.search).get("signin_error");
  const problem = code ? (problems[code] ?? problems.failed) : null;

  return (
    <div className="relative flex min-h-screen items-center justify-center px-4">
      <Scenery className="absolute inset-x-0 top-0 h-[55vh] w-full" />
      <div className="card relative w-full max-w-md p-8 text-center">
        <Leaf className="mx-auto mb-3 size-7 text-moss" />
        <h1 className="text-3xl font-semibold">Welcome to SwellWatch</h1>
        <p className="mt-2 text-muted">
          Pick a spot and the waves you like. Every day we tell you whether the weekend is worth it.
        </p>
        {problem && (
          <p role="alert" className="mt-5 rounded-2xl bg-clay-soft px-4 py-3 text-left text-sm">
            {problem}
          </p>
        )}
        {/* A plain link: sign-in is a full-page trip to Google and back. */}
        <a
          href={signInURL}
          className="mt-6 inline-flex w-full items-center justify-center gap-3 rounded-2xl border border-line bg-white px-5 py-3 font-semibold text-ink shadow-sm transition hover:bg-cream"
        >
          <GoogleLogo />
          Sign in with Google
        </a>
        <p className="mt-3 text-xs text-muted">We use your name and email only to sign you in.</p>
      </div>
    </div>
  );
}

function GoogleLogo() {
  return (
    <svg viewBox="0 0 48 48" className="size-5" aria-hidden="true">
      <path fill="#FFC107" d="M43.6 20.5H42V20H24v8h11.3C33.7 32.7 29.2 36 24 36c-6.6 0-12-5.4-12-12s5.4-12 12-12c3.1 0 5.8 1.2 7.9 3.1l5.7-5.7C34 6.1 29.3 4 24 4 12.9 4 4 12.9 4 24s8.9 20 20 20 20-8.9 20-20c0-1.3-.1-2.4-.4-3.5z" />
      <path fill="#FF3D00" d="m6.3 14.7 6.6 4.8C14.7 15.1 19 12 24 12c3.1 0 5.8 1.2 7.9 3.1l5.7-5.7C34 6.1 29.3 4 24 4 16.3 4 9.7 8.3 6.3 14.7z" />
      <path fill="#4CAF50" d="M24 44c5.2 0 9.9-2 13.4-5.2l-6.2-5.2C29.2 35.1 26.7 36 24 36c-5.2 0-9.6-3.3-11.3-8l-6.5 5C9.5 39.6 16.2 44 24 44z" />
      <path fill="#1976D2" d="M43.6 20.5H42V20H24v8h11.3c-.8 2.2-2.2 4.2-4.1 5.6l6.2 5.2C37 39.2 44 34 44 24c0-1.3-.1-2.4-.4-3.5z" />
    </svg>
  );
}
