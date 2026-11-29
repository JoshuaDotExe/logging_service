import { FormEvent, useState } from "react";
import { createStream, deleteStream, Stream } from "../services/streamApi";

type StreamsPanelProps = {
  streams: Stream[];
  selectedId?: string;
  onSelect: (id: string | undefined) => void;
  onChanged: () => Promise<void>;
};

export default function StreamsPanel({ streams, selectedId, onSelect, onChanged }: StreamsPanelProps) {
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function run(action: () => Promise<void>) {
    setBusy(true);
    setError(undefined);
    try {
      await action();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Request failed");
    } finally {
      setBusy(false);
    }
  }

  function handleCreate(event: FormEvent) {
    event.preventDefault();
    void run(async () => {
      const stream = await createStream(name.trim(), description.trim());
      setName("");
      setDescription("");
      await onChanged();
      onSelect(stream.id);
    });
  }

  function handleDelete(stream: Stream) {
    const confirmed = window.confirm(
      `Delete the stream "${stream.name}"? Its API keys stop working immediately. Its logs are kept.`,
    );
    if (!confirmed) {
      return;
    }
    void run(async () => {
      await deleteStream(stream.id);
      if (selectedId === stream.id) {
        onSelect(undefined);
      }
      await onChanged();
    });
  }

  return (
    <section className="panel" aria-labelledby="streams-heading">
      <h2 id="streams-heading">Streams</h2>
      {error && <div role="alert">{error}</div>}
      {streams.length === 0 ? (
        <p>No streams yet. Create one to start collecting logs.</p>
      ) : (
        <ul className="stream-list">
          {streams.map((stream) => (
            <li key={stream.id} className={stream.id === selectedId ? "selected" : undefined}>
              <button type="button" className="stream-select" onClick={() => onSelect(stream.id)}>
                <strong>{stream.name}</strong>
                {stream.description && <span> {stream.description}</span>}
                <small> created {new Date(stream.created_at).toLocaleString()}</small>
              </button>
              <button type="button" disabled={busy} onClick={() => handleDelete(stream)}>
                Delete
              </button>
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={handleCreate} className="inline-form">
        <label>
          Name
          <input value={name} maxLength={100} required onChange={(e) => setName(e.target.value)} />
        </label>
        <label>
          Description
          <input value={description} maxLength={500} onChange={(e) => setDescription(e.target.value)} />
        </label>
        <button type="submit" disabled={busy || name.trim() === ""}>
          Create stream
        </button>
      </form>
    </section>
  );
}
