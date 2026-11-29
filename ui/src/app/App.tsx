import { apiKeyStorageKey, getAccessToken } from "./auth";
import { login } from "../services/accountApi";
import AppRoutes from "./routes";
import { NavLink, useLocation } from "react-router-dom";

const apiEndpoints = [
  ["POST", "/api/account", "Create an account"],
  ["POST", "/api/account/login", "Sign in"],
  ["GET", "/api/account", "Read the signed-in account"],
  ["ANY", "/api/stream/*", "Manage log streams"],
  ["ANY", "/api/logkey/*", "Manage log keys"],
  ["ANY", "/api/logs", "Ingest and query logs"],
];

async function responseBody(response: Response) {
  const text = await response.text();
  if (!text) {
    return null;
  }

  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}

function formatServerResponse(value: unknown) {
  return typeof value === "string" ? value : JSON.stringify(value, null, 2);
}

function showServerResponse(value: unknown) {
  const output = document.getElementById("log-console");
  if (output) {
    output.textContent = formatServerResponse(value);
  }
}

async function createAccount(username: string, email: string, password: string) {
  const res = await fetch("/api/account", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ username, email, password }),
  });

  const body = await responseBody(res);
  if (!res.ok) {
    throw new Error(formatServerResponse(body ?? `Account creation failed (${res.status})`));
  }

  await login(username, password);
  const detailsResponse = await getAccountDetails();
  const details = await responseBody(detailsResponse);
  if (!detailsResponse.ok) {
    throw new Error(formatServerResponse(details ?? `Account lookup failed (${detailsResponse.status})`));
  }

  showServerResponse(details);
  return details;
}

function getAccountDetails() {
  const token = getAccessToken();
  if (!token) {
    return Promise.reject(new Error("Login required"));
  }

  return fetch("/api/account", {
    method: "GET",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${token}`,
    },
  });
}

function postLog(log: string) {
  return fetch("/api/logs", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ log }),
  });
}

function deleteAccount() {
  const token = getAccessToken();
  if (!token) {
    return Promise.reject(new Error("Login required"));
  }

  return fetch(`/api/account`, {
    method: "DELETE",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${token}`,
    },
  });
}

async function createLog(logInput: string) {
  const apiKey = sessionStorage.getItem(apiKeyStorageKey);
  if (!apiKey) {
    return Promise.reject(new Error("API key required"));
  }

  const res = await fetch("/api/logs", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-API-Key": apiKey,
    },
    body: JSON.stringify({ log: logInput }),
  });
  showServerResponse(await res.text());
  return res;
}

async function getLogs() {
  const apiKey = sessionStorage.getItem(apiKeyStorageKey);
  if (!apiKey) {
    return Promise.reject(new Error("API key required"));
  }

  const res = await fetch("/api/logs", {
    method: "GET",
    headers: {
      "Content-Type": "application/json",
      "X-API-Key": apiKey,
    },
  });
  showServerResponse(await res.text());
  return res;
}

export default function App() {
  const { pathname } = useLocation();
  const pageTitles: Record<string, string> = {
    "/": "Home Page",
    "/login": "Login Page",
    "/create-account": "Create Account Page",
    "/logs": "Logs Product Page",
    "/logs/view": "Logs View Page",
    "/documentation": "Documentation Page",
  };

  return (
    <main>
      <div id="top-bar" className="top-bar">
        <div id="page-title" className="page-title">
          {pageTitles[pathname] ?? "Page Not Found"}
        </div>
        <div className="nav-bar">
          <NavLink to="/" className="nav-item">
            Home
          </NavLink>
          <NavLink to="/logs" className="nav-item">
            Logging Services
          </NavLink>
          <NavLink to="/create-account" className="nav-item">
            Register
          </NavLink >
          <NavLink to="/documentation" className="nav-item">
            Documentation
          </NavLink>
          <NavLink to="/logs/view" className="nav-item">
            View Logs
          </NavLink>
        </div>
      </div>
      
      <AppRoutes />
    </main>
  );
}
