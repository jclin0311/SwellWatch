import { useState, type FormEvent } from "react";
import { ArrowRight, Leaf } from "lucide-react";
import { Scenery } from "../components/Scenery";
import { useUser } from "../user";

const validId = /^[A-Za-z0-9_.-]{2,32}$/;

export function Welcome() {
  const { signIn } = useUser();
  const [id, setId] = useState("");
  const ok = validId.test(id.trim());

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ok) signIn(id.trim());
  };

  return (
    <div className="relative flex min-h-screen items-center justify-center px-4">
      <Scenery className="absolute inset-x-0 top-0 h-[55vh] w-full" />
      <form onSubmit={submit} className="card relative w-full max-w-md p-8 text-center">
        <Leaf className="mx-auto mb-3 size-7 text-moss" />
        <h1 className="text-3xl font-semibold">Welcome to SwellWatch</h1>
        <p className="mt-2 text-muted">
          Pick a spot and the waves you like. Every day we tell you whether the weekend is worth it.
        </p>
        <label className="mt-6 block text-left text-sm font-semibold">
          Your user name
          <input
            autoFocus
            value={id}
            onChange={(e) => setId(e.target.value)}
            placeholder="e.g. jc"
            className="field mt-1.5"
          />
        </label>
        <p className="mt-1.5 text-left text-xs text-muted">2–32 letters, numbers, dots, dashes or underscores.</p>
        <button
          disabled={!ok}
          className="mt-6 inline-flex w-full items-center justify-center gap-2 rounded-2xl bg-moss px-5 py-3 font-semibold text-cream transition hover:bg-forest disabled:opacity-50"
        >
          Continue <ArrowRight className="size-4" />
        </button>
      </form>
    </div>
  );
}
