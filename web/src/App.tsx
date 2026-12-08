import type { ReactNode } from "react";
import { Navigate, Route, Routes } from "react-router";
import { useUser } from "./user";
import { ErrorNote, Loading } from "./components/ui";
import { Layout } from "./components/Layout";
import { Welcome } from "./pages/Welcome";
import { Weekend } from "./pages/Weekend";
import { Settings } from "./pages/Settings";
import { History } from "./pages/History";

export function App() {
  const { me, loading, error } = useUser();
  if (loading) return <Centered><Loading /></Centered>;
  if (error) return <Centered><ErrorNote error={error} /></Centered>;
  if (!me) return <Welcome />;
  return (
    <Layout>
      <Routes>
        <Route path="/" element={<Weekend />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="/history" element={<History />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </Layout>
  );
}

function Centered({ children }: { children: ReactNode }) {
  return <div className="flex min-h-screen items-center justify-center px-4">{children}</div>;
}
