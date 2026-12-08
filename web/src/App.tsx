import { Navigate, Route, Routes } from "react-router";
import { useUser } from "./user";
import { Layout } from "./components/Layout";
import { Welcome } from "./pages/Welcome";
import { Weekend } from "./pages/Weekend";
import { Settings } from "./pages/Settings";
import { History } from "./pages/History";

export function App() {
  const { userId } = useUser();
  if (!userId) return <Welcome />;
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
