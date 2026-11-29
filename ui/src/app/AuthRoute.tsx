import { useEffect, useState } from "react";
import { Navigate, Outlet } from "react-router-dom";
import { getAccessTokenSession, logout } from "./auth";

type AuthStatus = "checking" | "authenticated" | "unauthenticated" | "error";

type AuthRouteProps = {
  require: "authenticated" | "guest";
};

export default function AuthRoute({ require }: AuthRouteProps) {
  const [status, setStatus] = useState<AuthStatus>("checking");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const session = getAccessTokenSession();

    if (!session) {
      setStatus("unauthenticated");
      return () => controller.abort();
    }

    setStatus("checking");

    const checkExpiry = () => {
      const current = getAccessTokenSession();
      if (!current) {
        controller.abort();
        setStatus("unauthenticated");
      } else if (current.token !== session.token || current.expiry !== session.expiry) {
        setAttempt((value) => value + 1);
      } else {
        timer = setTimeout(checkExpiry, Math.min(current.expiry - Date.now(), 2_147_483_647));
      }
    };
    checkExpiry();

    void fetch("/api/account", {
      headers: { Authorization: `Bearer ${session.token}` },
      cache: "no-store",
      signal: controller.signal,
    })
      .then((response) => {
        if (controller.signal.aborted) return;
        const current = getAccessTokenSession();
        if (!current) {
          setStatus("unauthenticated");
        } else if (current.token !== session.token || current.expiry !== session.expiry) {
          setAttempt((value) => value + 1);
        } else if (response.status === 401 || response.status === 403) {
          logout();
          setStatus("unauthenticated");
        } else if (!response.ok) {
          console.error(`Account verification failed (${response.status})`);
          setStatus("error");
        } else {
          setStatus("authenticated");
        }
      })
      .catch((error: unknown) => {
        if (!controller.signal.aborted) {
          console.error("Account verification failed", error);
          setStatus("error");
        }
      });

    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [attempt]);

  if (status === "checking") {
    return <p role="status">Checking login...</p>;
  }
  if (status === "error") {
    return (
      <div role="alert">
        <p>Unable to verify your login. Please try again.</p>
        <button type="button" onClick={() => setAttempt((value) => value + 1)}>
          Retry
        </button>
      </div>
    );
  }
  if (require === "authenticated" && status === "unauthenticated") {
    return <Navigate to="/login" replace />;
  }
  if (require === "guest" && status === "authenticated") {
    return <Navigate to="/" replace />;
  }
  return <Outlet />;
}
