import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  createKey,
  CreatedLogKey,
  deleteKey,
  KeyScope,
  listStreamKeys,
  LogKey,
  submitLog,
} from "../services/streamApi";

const allScopes: KeyScope[] = ["read", "write", "delete"];

function keyStatus(key: LogKey): string {
  if (key.soft_deleted || key.deactivated_at) return "revoked";
  if (new Date(key.expires_at).getTime() <= Date.now()) return "expired";
  return "active";
}

export default function KeysPanel({ streamId }: { streamId: string }) {
  const [keys, setKeys] = useState<LogKey[]>([]);
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<KeyScope[]>(["write"]);
  const [created, setCreated] = useState<CreatedLogKey>();
  const [testLog, setTestLog] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [notice, setNotice] = useState<string>();

  const reload = useCallback(async () => {
    setKeys(await listStreamKeys(streamId));
  }, [streamId]);

  useEffect(() => {
    // The secret of a new key is only shown once and belongs to one stream.
    setCreated(undefined);
    setNotice(undefined);
    setError(undefined);
    let cancelled = false;
    listStreamKeys(streamId)
      .then((loaded) => !cancelled && setKeys(loaded))
      .catch((err: unknown) => {
        if (!cancelled) setError(err instanceof Error ? err.message : "Failed to load API keys");
      });
    return () => {
      cancelled = true;
    };
  }, [streamId]);

  async function run(action: () => Promise<void>) {
    setBusy(true);
    setError(undefined);
    setNotice(undefined);
    try {
      await action();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Request failed");
    } finally {
      setBusy(false);
    }
  }

  function toggleScope(scope: KeyScope) {
    setScopes((current) =>
      current.includes(scope) ? current.filter((value) => value !== scope) : [...current, scope],
    );
  }

  function handleCreate(event: FormEvent) {
    event.preventDefault();
    void run(async () => {
      setCreated(await createKey(streamId, name.trim(), scopes));
      setName("");
      await reload();
    });
  }

  function handleDelete(key: LogKey) {
    if (!window.confirm(`Revoke the API key "${key.name || key.id}"?`)) {
      return;
    }
    void run(async () => {
      await deleteKey(key.id);
      await reload();
    });
  }

  function handleTestLog(event: FormEvent) {
    event.preventDefault();
    if (!created) return;
    void run(async () => {
      await submitLog(created.api_key, testLog || "Test log message");
      setTestLog("");
      setNotice("Log submitted.");
    });
  }

  return (
    <section className="panel" aria-labelledby="keys-heading">
      <h2 id="keys-heading">API keys</h2>
      <p>Every key on this stream opens the same door; its scopes decide what it can do.</p>
      {error && <div role="alert">{error}</div>}
      {notice && <div role="status">{notice}</div>}
      {keys.length === 0 ? (
        <p>This stream has no API keys.</p>
      ) : (
        <table>
          <thead>
            <tr>
              <th>Name</th>
              <th>ID</th>
              <th>Scopes</th>
              <th>Created</th>
              <th>Expires</th>
              <th>Status</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {keys.map((key) => (
              <tr key={key.id}>
                <td>{key.name || "(unnamed)"}</td>
                <td>
                  <code>{key.id}</code>
                </td>
                <td>{key.scopes.join(", ")}</td>
                <td>{new Date(key.created_at).toLocaleString()}</td>
                <td>{new Date(key.expires_at).toLocaleString()}</td>
                <td>{keyStatus(key)}</td>
                <td>
                  <button type="button" disabled={busy || keyStatus(key) === "revoked"} onClick={() => handleDelete(key)}>
                    Revoke
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <form onSubmit={handleCreate} className="inline-form">
        <label>
          Key name
          <input value={name} maxLength={100} onChange={(e) => setName(e.target.value)} />
        </label>
        <fieldset>
          <legend>Scopes</legend>
          {allScopes.map((scope) => (
            <label key={scope}>
              <input type="checkbox" checked={scopes.includes(scope)} onChange={() => toggleScope(scope)} />
              {scope}
            </label>
          ))}
        </fieldset>
        <button type="submit" disabled={busy || scopes.length === 0}>
          Create API key
        </button>
      </form>

      {created && (
        <div className="new-key" role="status">
          <p>
            Copy this key now. It is not stored and cannot be shown again.
          </p>
          <code>{created.api_key}</code>
          {created.scopes.includes("write") && (
            <form onSubmit={handleTestLog} className="inline-form">
              <label>
                Test log
                <input value={testLog} onChange={(e) => setTestLog(e.target.value)} placeholder="Log message" />
              </label>
              <button type="submit" disabled={busy}>
                Send test log
              </button>
            </form>
          )}
        </div>
      )}
    </section>
  );
}
