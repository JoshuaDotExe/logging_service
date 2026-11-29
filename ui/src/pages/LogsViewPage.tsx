import { useCallback, useEffect, useState } from "react";
import KeysPanel from "../components/KeysPanel";
import LogsPanel from "../components/LogsPanel";
import StreamsPanel from "../components/StreamsPanel";
import { listStreams, Stream, createStream as apiCreateStream } from "../services/streamApi";

export default function LogsViewPage() {
  const [streams, setStreams] = useState<Stream[]>([]);
  const [selectedId, setSelectedId] = useState<string>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string>();

  const reload = useCallback(async () => {
    try {
      const loaded = await listStreams();
      setStreams(loaded);
      setSelectedId((current) => (loaded.some((stream) => stream.id === current) ? current : loaded[0]?.id));
      setError(undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load streams");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  const selected = streams.find((stream) => stream.id === selectedId);

  if (loading) {
    return <p role="status">Loading streams...</p>;
  }

  return (
    <div className="streams-page">
      {error && <div role="alert">{error}</div>}
      <StreamsPanel streams={streams} selectedId={selectedId} onSelect={setSelectedId} onChanged={reload} />
      {selected && (
        <>
          <h2>{selected.name}</h2>
          <KeysPanel streamId={selected.id} />
          <LogsPanel streamId={selected.id} />
        </>
      )}
    </div>
  );
}
