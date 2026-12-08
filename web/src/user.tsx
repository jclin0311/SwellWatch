// Who is signed in. The server keeps the session in an HttpOnly cookie that
// scripts cannot read, so the page asks GET /me: an account when signed in,
// 401 when not.
import { createContext, useContext, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "./api";
import type { Account } from "./types";

export const meKey = ["me"] as const;

type UserState = {
  me: Account | null | undefined; // undefined while loading
  loading: boolean;
  error: Error | null;
  signOut: () => Promise<void>;
};

const UserContext = createContext<UserState | null>(null);

export function UserProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient();
  const me = useQuery({
    queryKey: meKey,
    queryFn: async () => {
      try {
        return await api.me();
      } catch (e) {
        if (e instanceof ApiError && e.status === 401) return null;
        throw e;
      }
    },
    staleTime: Infinity,
  });

  const value: UserState = {
    me: me.data,
    loading: me.isLoading,
    error: me.error,
    signOut: async () => {
      await api.signOut().catch(() => {}); // the cookie is cleared either way
      queryClient.removeQueries({ predicate: (q) => q.queryKey[0] !== meKey[0] });
      queryClient.setQueryData(meKey, null);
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
export function useMe(): Account {
  const { me } = useUser();
  if (!me) throw new Error("not signed in");
  return me;
}

export function useUserId(): string {
  return useMe().user_id;
}
