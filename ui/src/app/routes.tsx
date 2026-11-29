import { Route, Routes } from "react-router-dom";
import LoginPage from "../pages/LoginPage";
import LogsPage from "../pages/LogsProductPage";
import LogsViewPage from "../pages/LogsViewPage";
import DocumentationPage from "../pages/DocumentationPage";
import HomePage from "../pages/HomePage";
import AuthRoute from "./AuthRoute";
import CreateAccountPage from "../pages/CreateAccountPage";

export default function AppRoutes() {
  return (
    <Routes>
      <Route path="/" element={<HomePage />} />
      <Route element={<AuthRoute require="guest" />}>
        <Route path="/login" element={<LoginPage />} />
        <Route path="/create-account" element={<CreateAccountPage />} />
      </Route>
      <Route path="/logs" element={<LogsPage />} />
      <Route element={<AuthRoute require="authenticated" />}>
        <Route path="/logs/view" element={<LogsViewPage />} />
      </Route>
      <Route path="/documentation" element={<DocumentationPage />} />
      <Route path="*" element={<h1>Page not found</h1>} />
    </Routes>
  );
}
