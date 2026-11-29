import { getAccessToken } from "../app/auth";

export type Stream = {
  id: string;
  name: string;
  description: string;
  created_at: string;
};

export type KeyScope = "read" | "write" | "delete";

// Metadata only: the API never returns a key's secret after creation.
export type LogKey = {
  id: string;
  stream_id: string;
  name: string;
  scopes: KeyScope[];
  created_at: string;
  expires_at: string;
  soft_deleted: boolean;
  deactivated_at: string | null;
};

export type CreatedLogKey = LogKey & { api_key: string };

export type Log = {
  id: string;
  key_id: string;
  log: string;
  created_at: string;
};

export type LogCursor = {
  cursorId: string;
  cursorCreatedAt: string;
};

export type LogPage = {
  logs: Log[];
  cursor_id?: string;
  cursor_created_at?: string;
};

export class SessionExpiredError extends Error {
  constructor() {
    super("Your session has expired. Please log in again.");
  }
}

function authHeaders(extra: Record<string, string> = {}): Record<string, string> {
  const token = getAccessToken();
  if (!token) {
    throw new SessionExpiredError();
  }
  return { Authorization: `Bearer ${token}`, ...extra };
}

async function failure(response: Response, action: string, bearerAuth = true): Promise<Error> {
  if (bearerAuth && response.status === 401) {
    return new SessionExpiredError();
  }
  try {
    const body: unknown = await response.json();
    if (typeof body === "object" && body !== null && "error" in body && typeof body.error === "string") {
      return new Error(`${action}: ${body.error}`);
    }
  } catch {
    // Fall through to the status code.
  }
  return new Error(`${action} (${response.status})`);
}

async function request<T>(path: string, action: string, init: RequestInit = {}): Promise<T> {
  const json = typeof init.body === "string";
  const response = await fetch(path, {
    cache: "no-store",
    ...init,
    headers: authHeaders(json ? { "Content-Type": "application/json" } : {}),
  });
  if (!response.ok) {
    throw await failure(response, action);
  }
  if (response.status === 204) {
    return undefined as T;
  }
  return (await response.json()) as T;
}

export async function listStreams(): Promise<Stream[]> {
  const body = await request<{ streams: Stream[] }>("/api/stream", "Failed to load streams");
  return body.streams;
}

export function createStream(name: string, description: string): Promise<Stream> {
  return request<Stream>("/api/stream", "Failed to create stream", {
    method: "POST",
    body: JSON.stringify({ name, description }),
  });
}

export function deleteStream(id: string): Promise<void> {
  return request<void>(`/api/stream/${encodeURIComponent(id)}`, "Failed to delete stream", {
    method: "DELETE",
  });
}

export async function listStreamKeys(streamId: string): Promise<LogKey[]> {
  const body = await request<{ keys: LogKey[] }>(
    `/api/stream/${encodeURIComponent(streamId)}/keys`,
    "Failed to load API keys",
  );
  return body.keys;
}

export function createKey(streamId: string, name: string, scopes: KeyScope[]): Promise<CreatedLogKey> {
  return request<CreatedLogKey>("/api/logkey", "Failed to create API key", {
    method: "POST",
    body: JSON.stringify({ stream_id: streamId, name, scopes }),
  });
}

export function deleteKey(id: string): Promise<void> {
  return request<void>(`/api/logkey/${encodeURIComponent(id)}`, "Failed to delete API key", {
    method: "DELETE",
  });
}

// Writes a log with an API key, the way a client application would.
export async function submitLog(apiKey: string, log: string): Promise<void> {
  const response = await fetch("/api/logs", {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-API-Key": apiKey },
    body: JSON.stringify({ log }),
  });
  if (!response.ok) {
    throw await failure(response, "Failed to submit log", false);
  }
}

export function fetchStreamLogs(streamId: string, limit: number, cursor?: LogCursor): Promise<LogPage> {
  const params = new URLSearchParams({ limit: String(limit) });
  if (cursor) {
    params.set("cursor_id", cursor.cursorId);
    params.set("cursor_created_at", cursor.cursorCreatedAt);
  }
  return request<LogPage>(
    `/api/logs/streams/${encodeURIComponent(streamId)}?${params.toString()}`,
    "Failed to fetch logs",
  );
}

// Cursor format used by the live stream's event IDs and Last-Event-ID header.
export function eventCursor(log: Log): string {
  return `${log.created_at}|${log.id}`;
}

export type FollowOptions = {
  signal: AbortSignal;
  lastEventId?: string;
  onLog: (log: Log, eventId: string) => void;
};

export type FollowEnd = { reason: string } | null;

// Follows a stream until the server closes it or the signal aborts. The
// server sends a final "close" event with a reason when access ends; null
// means the connection simply dropped.
export async function followStreamLogs(streamId: string, options: FollowOptions): Promise<FollowEnd> {
  const headers = authHeaders({ Accept: "text/event-stream" });
  if (options.lastEventId) {
    headers["Last-Event-ID"] = options.lastEventId;
  }
  const response = await fetch(`/api/logs/streams/${encodeURIComponent(streamId)}/live`, {
    headers,
    cache: "no-store",
    signal: options.signal,
  });
  if (!response.ok || !response.body) {
    throw await failure(response, "Failed to open live stream");
  }

  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
  let buffer = "";
  for (;;) {
    const { done, value } = await reader.read();
    if (done) {
      return null;
    }
    buffer += value.replace(/\r\n/g, "\n");
    let end: number;
    while ((end = buffer.indexOf("\n\n")) !== -1) {
      const event = parseEvent(buffer.slice(0, end));
      buffer = buffer.slice(end + 2);
      if (event === undefined) {
        continue;
      }
      if (event.event === "close") {
        const body: unknown = JSON.parse(event.data);
        const reason =
          typeof body === "object" && body !== null && "reason" in body && typeof body.reason === "string"
            ? body.reason
            : "closed";
        return { reason };
      }
      if (event.event === "log") {
        options.onLog(JSON.parse(event.data) as Log, event.id);
      }
    }
  }
}

function parseEvent(block: string): { id: string; event: string; data: string } | undefined {
  let id = "";
  let event = "";
  const data: string[] = [];
  for (const line of block.split("\n")) {
    if (line.startsWith(":")) {
      continue; // comment, used for keep-alives
    }
    const separator = line.indexOf(":");
    const field = separator === -1 ? line : line.slice(0, separator);
    const fieldValue = separator === -1 ? "" : line.slice(separator + 1).replace(/^ /, "");
    if (field === "id") id = fieldValue;
    else if (field === "event") event = fieldValue;
    else if (field === "data") data.push(fieldValue);
  }
  return event === "" ? undefined : { id, event, data: data.join("\n") };
}
