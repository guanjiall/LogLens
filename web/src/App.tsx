import { useEffect, useState } from 'react';
import './App.css';

interface HealthPayload {
  status: string;
  service: string;
  version: string;
}

export default function App() {
  const [health, setHealth] = useState<HealthPayload | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    fetch('/healthz')
      .then(async (res) => {
        if (!res.ok) {
          throw new Error(`HTTP ${res.status}`);
        }
        return (await res.json()) as HealthPayload;
      })
      .then((data) => {
        if (active) {
          setHealth(data);
          setError(null);
        }
      })
      .catch((err: unknown) => {
        if (active) {
          setError(err instanceof Error ? err.message : 'Unable to reach /healthz');
        }
      });

    return () => {
      active = false;
    };
  }, []);

  return (
    <div className="shell">
      <header className="header">
        <div className="brand">
          <span className="brand-dot" aria-hidden="true" />
          <span className="brand-name">LogLens</span>
          <span className="badge">Phase 1 Scaffold</span>
        </div>
        <div className={`status-pill ${health?.status === 'ok' ? 'ok' : error ? 'err' : 'loading'}`}>
          <span className="status-indicator" aria-hidden="true" />
          {health?.status === 'ok'
            ? `Backend healthy (${health.version})`
            : error
              ? `Health check failed: ${error}`
              : 'Checking /healthz...'}
        </div>
      </header>

      <main className="main">
        <section className="hero">
          <h1>LogLens is running</h1>
          <p className="subtitle">
            Single-binary Go server with embedded React + TypeScript + Vite assets, backed by an
            internal-only VictoriaLogs instance and SQLite metadata storage.
          </p>
        </section>

        <section className="grid" aria-label="Architecture summary">
          <article className="card">
            <h2>Embedded Frontend</h2>
            <p>
              Compiled with Vite and embedded directly into the Go binary via <code>embed.FS</code>.
              Full search, facets, histograms, and log detail views arrive in upcoming PRs.
            </p>
          </article>

          <article className="card">
            <h2>Internal-Only VictoriaLogs</h2>
            <p>
              VictoriaLogs runs exclusively on the internal Docker network with zero host port
              exposure. All ingestion uses low-cardinality stream fields.
            </p>
          </article>

          <article className="card">
            <h2>Synthetic Demo Seeder</h2>
            <p>
              Run <code>make seed</code> to populate 100% synthetic bilingual logs, exceptions,
              multi-service traces, and masked HTTP snapshots.
            </p>
          </article>
        </section>
      </main>
    </div>
  );
}
