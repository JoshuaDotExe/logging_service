import { storeAccessToken } from "../app/auth";

type LoginResponse = {
  access_token: string;
  token_type: "Bearer";
  expires_in: number;
};

function isLoginResponse(value: unknown): value is LoginResponse {
  if (typeof value !== "object" || value === null) {
    return false;
  }
  return (
    "access_token" in value &&
    typeof value.access_token === "string" &&
    value.access_token.length > 0 &&
    "token_type" in value &&
    value.token_type === "Bearer" &&
    "expires_in" in value &&
    typeof value.expires_in === "number" &&
    Number.isFinite(value.expires_in) &&
    value.expires_in > 0
  );
}

export async function login(username: string, password: string) {
  const response = await fetch("/api/account/login", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username, password }),
  });

  if (!response.ok) {
    if (response.status === 401) {
      throw new Error("Invalid credentials or account unavailable.");
    }
    throw new Error(`Login failed (${response.status}). Please try again.`);
  }

  const body: unknown = await response.json();
  if (!isLoginResponse(body)) {
    throw new Error("Login returned an invalid response.");
  }
  storeAccessToken(body.access_token, body.expires_in);
}
