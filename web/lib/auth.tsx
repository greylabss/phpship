"use client";

import { createContext, useCallback, useContext, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { ApiError, api, setCsrf, type Me } from "@/lib/api";

interface AuthState {
  me: Me | null;
  loading: boolean;
  login: (email: string, password: string) => Promise<void>;
  setup: (email: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
}

const AuthContext = createContext<AuthState>({
  me: null,
  loading: true,
  login: async () => {},
  setup: async () => {},
  logout: async () => {},
});

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [me, setMe] = useState<Me | null>(null);
  const [loading, setLoading] = useState(true);
  const router = useRouter();

  useEffect(() => {
    let live = true;
    api
      .me()
      .then((m) => {
        if (!live) return;
        setCsrf(m.csrf);
        setMe(m);
      })
      .catch(() => {
        if (live) setMe(null);
      })
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, []);

  const login = useCallback(
    async (email: string, password: string) => {
      const m = await api.login(email, password);
      setCsrf(m.csrf);
      setMe(m);
      router.push("/");
    },
    [router]
  );

  const setup = useCallback(
    async (email: string, password: string) => {
      const m = await api.setup(email, password);
      setCsrf(m.csrf);
      setMe(m);
      router.push("/");
    },
    [router]
  );

  const logout = useCallback(async () => {
    try {
      await api.logout();
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 401)) throw e;
    }
    setCsrf("");
    setMe(null);
    router.push("/login");
  }, [router]);

  return <AuthContext.Provider value={{ me, loading, login, setup, logout }}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  return useContext(AuthContext);
}

// RequireAuth redirects to /login when no session exists. Admin pages
// pass admin to also bounce members back to the project list.
export function RequireAuth({ admin = false, children }: { admin?: boolean; children: React.ReactNode }) {
  const { me, loading } = useAuth();
  const router = useRouter();

  useEffect(() => {
    if (loading) return;
    if (!me) router.replace("/login");
    else if (admin && me.role !== "admin") router.replace("/");
  }, [loading, me, admin, router]);

  if (loading || !me || (admin && me.role !== "admin")) {
    return <div className="flex min-h-screen items-center justify-center text-sm text-muted-foreground">Loading…</div>;
  }
  return <>{children}</>;
}
