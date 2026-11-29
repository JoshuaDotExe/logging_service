const accessTokenKey = "logging-service.access-token";
const accessTokenExpiryKey = "logging-service.access-token-expiry";
export const apiKeyStorageKey = "apiKey";

export function logout() {
  sessionStorage.removeItem(accessTokenKey);
  sessionStorage.removeItem(accessTokenExpiryKey);
  sessionStorage.removeItem(apiKeyStorageKey);
}

export function getAccessTokenSession() {
  const token = sessionStorage.getItem(accessTokenKey);
  const expiry = Number(sessionStorage.getItem(accessTokenExpiryKey));

  if (!token || !Number.isFinite(expiry) || expiry <= Date.now()) {
    logout();
    return null;
  }

  return { token, expiry };
}

export function getAccessToken() {
  return getAccessTokenSession()?.token ?? null;
}

export function storeAccessToken(token: string, expiresIn: number) {
  sessionStorage.removeItem(apiKeyStorageKey);
  sessionStorage.setItem(accessTokenKey, token);
  sessionStorage.setItem(accessTokenExpiryKey, String(Date.now() + expiresIn * 1000));
}
