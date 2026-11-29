import { useCallback, useEffect, useRef, useState } from "react";
import {
  eventCursor,
  fetchStreamLogs,
  followStreamLogs,
  Log,
  LogCursor,
  SessionExpiredError,
} from "../services/streamApi";

const pageSize = 10;
const maxLiveLogs = 200;
const reconnectDelayMs = 2000;

function sleep(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    const timer = setTimeout(resolve, ms);
    signal.addEventListener(
      "abort",
      () => {
        clearTimeout(timer);
        resolve();
      },
      { once: true },
    );
  });
}

export default function LogsPanel({ streamId }: { streamId: string }) {
  const [logs, setLogs] = useState<Log[]>([]);
  const [pageCursors, setPageCursors] = useState<(LogCursor | undefined)[]>([undefined]);
  const [nextCursor, setNextCursor] = useState<LogCursor>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string>();
  const [live, setLive] = useState(false);
  const [liveLogs, setLiveLogs] = useState<Log[]>([]);
  const newestEventId = useRef<string>();
  const currentStream = useRef(streamId);

  const loadPage = useCallback(
    async (cursors: (LogCursor | undefined)[]) => {
      setLoading(true);
      setError(undefined);
      try {
        const page = await fetchStreamLogs(streamId, pageSize, cursors[cursors.length - 1]);
        if (currentStream.current !== streamId) return false;
        setLogs(page.logs);
        setPageCursors(cursors);
        setNextCursor(
          page.cursor_id && page.cursor_created_at
            ? { cursorId: page.cursor_id, cursorCreatedAt: page.cursor_created_at }
            : undefined,
        );
        if (cursors.length === 1) {
          newestEventId.current = page.logs.length > 0 ? eventCursor(page.logs[0]) : undefined;
        }
        return true;
      } catch (err) {
        if (currentStream.current === streamId) {
          setError(err instanceof Error ? err.message : "Failed to fetch logs");
        }
        return false;
      } finally {
        if (currentStream.current === streamId) setLoading(false);
      }
    },
    [streamId],
  );

  useEffect(() => {
    currentStream.current = streamId;
    setLive(false);
    setLiveLogs([]);
    setLogs([]);
    setNextCursor(undefined);
    newestEventId.current = undefined;
    void loadPage([undefined]);
  }, [streamId, loadPage]);

  useEffect(() => {
    if (!live) return;
    const controller = new AbortController();
    void (async () => {
      let lastEventId = newestEventId.current;
      while (!controller.signal.aborted) {
        try {
          const end = await followStreamLogs(streamId, {
            signal: controller.signal,
            lastEventId,
            onLog: (log, eventId) => {
              lastEventId = eventId;
              setLiveLogs((current) =>
                current.some((existing) => existing.id === log.id)
                  ? current
                  : [log, ...current].slice(0, maxLiveLogs),
              );
            },
          });
          if (end?.reason === "access_revoked") {
            setError("Live updates stopped: this stream or your access is no longer available.");
            setLive(false);
            return;
          }
        } catch (err) {
          if (controller.signal.aborted) return;
          setError(err instanceof Error ? err.message : "Live stream failed");
          if (err instanceof SessionExpiredError) {
            setLive(false);
            return;
          }
        }
        // The server closes the stream when the token expires and the
        // connection can drop; resume from the last log seen.
        await sleep(reconnectDelayMs, controller.signal);
      }
    })();
    return () => controller.abort();
  }, [live, streamId]);

  async function toggleLive() {
    if (live) {
      setLive(false);
      return;
    }
    setLiveLogs([]);
    if (await loadPage([undefined])) {
      setError(undefined);
      setLive(true);
    }
  }

  const onFirstPage = pageCursors.length === 1;
  const shown = onFirstPage
    ? [...liveLogs.filter((entry) => !logs.some((existing) => existing.id === entry.id)), ...logs]
    : logs;

  return (
    <section className="panel" aria-labelledby="logs-heading">
      <h2 id="logs-heading">Logs</h2>
      <div className="button-row">
        <button type="button" disabled={loading} onClick={() => void loadPage([undefined])}>
          Refresh
        </button>
        <button
          type="button"
          disabled={loading || pageCursors.length <= 1}
          onClick={() => void loadPage(pageCursors.slice(0, -1))}
        >
          Previous page
        </button>
        <button
          type="button"
          disabled={loading || !nextCursor}
          onClick={() => nextCursor && void loadPage([...pageCursors, nextCursor])}
        >
          Next page
        </button>
        <label>
          <input type="checkbox" checked={live} onChange={() => void toggleLive()} />
          Live
        </label>
      </div>
      {error && <div role="alert">{error}</div>}
      {live && <div role="status">Streaming new logs as they arrive.</div>}
      {shown.length === 0 && !loading ? (
        <p>No logs yet.</p>
      ) : (
        <ul className="log-lines">
          {shown.map((entry) => (
            <li key={entry.id}>
              <time dateTime={entry.created_at}>[{entry.created_at}]</time> {entry.log}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
