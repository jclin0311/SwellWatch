// Who is using the page. There is no login yet: the user id is remembered in
// this browser only. Replace this with real sign-in before going public.
import { createContext, useContext, useState, type ReactNode } from "react";

const KEY = "swellwatch.user";

type UserState = { userId: string | null; signIn: (id: string) => void; signOut: () => void };

const UserContext = createContext<UserState | null>(null);

export function UserProvider({ children }: { children: ReactNode }) {
  const [userId, setUserId] = useState<string | null>(() => localStorage.getItem(KEY));
  const value: UserState = {
    userId,
    signIn: (id) => {
      localStorage.setItem(KEY, id);
      setUserId(id);
    },
    signOut: () => {
      localStorage.removeItem(KEY);
      setUserId(null);
    },
  };
  return <UserContext value={value}>{children}</UserContext>;
}

export function useUser() {
  const ctx = useContext(UserContext);
  if (!ctx) throw new Error("useUser outside UserProvider");
  return ctx;
}

/** For pages that only render once someone is signed in. */
export function useUserId(): string {
  const { userId } = useUser();
  if (!userId) throw new Error("no user");
  return userId;
}
