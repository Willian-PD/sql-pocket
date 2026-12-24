import { useEffect, useState } from 'react';
import {
  AlertTriangle,
  ChevronLeft,
  ChevronRight,
  Clock,
  History,
  Table2,
  Terminal,
} from 'lucide-react';
import type { HistoryEntry, QueryResult } from '../types/core';

interface Props {
  result: QueryResult | null;
  error: string | null;
  history: HistoryEntry[];
  busy: boolean;
  onPageChange: (nextPage: number) => void;
  onLoadHistorySql: (sql: string) => void;
}

export function ResultsPanel({
  result,
  error,
  history,
  busy,
  onPageChange,
  onLoadHistorySql,
}: Props) {
  const [tab, setTab] = useState<'result' | 'dbms' | 'history'>('result');
  const [copiedCell, setCopiedCell] = useState<string | null>(null);

  // Switch back to Resultado when a new execution error arrives so it is never missed (F2-ALTA-03).
  useEffect(() => {
    if (error) {
      setTab('result');
    }
  }, [error]);

  const hasDbms = Boolean(result?.dbmsOutput);

  function copyValue(val: unknown) {
    const str = val === null || val === undefined ? '' : String(val);
    void navigator.clipboard?.writeText(str);
    setCopiedCell(str.slice(0, 40));
    setTimeout(() => setCopiedCell(null), 1500);
  }

  return (
    <section className="flex-1 flex flex-col rounded-xl border border-slate-800 bg-slate-900/80 overflow-hidden min-h-[240px]">
      {/* Tabs */}
      <div className="flex items-center justify-between gap-2 border-b border-slate-800 bg-slate-900 px-3 py-2">
        <div className="flex items-center gap-1" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'result'}
            onClick={() => setTab('result')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium cursor-pointer ${
              tab === 'result' ? 'bg-slate-800 text-sky-300' : 'text-slate-400 hover:text-slate-200'
            }`}
          >
            <Table2 className="h-3.5 w-3.5" />
            Resultado
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={tab === 'dbms'}
            onClick={() => setTab('dbms')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium cursor-pointer ${
              tab === 'dbms' ? 'bg-slate-800 text-sky-300' : 'text-slate-400 hover:text-slate-200'
            }`}
          >
            <Terminal className="h-3.5 w-3.5" />
            DBMS_OUTPUT
            {hasDbms && <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />}
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={tab === 'history'}
            onClick={() => setTab('history')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium cursor-pointer ${
              tab === 'history' ? 'bg-slate-800 text-sky-300' : 'text-slate-400 hover:text-slate-200'
            }`}
          >
            <History className="h-3.5 w-3.5" />
            Histórico ({history.length})
          </button>
        </div>

        <div className="flex items-center gap-2 text-[11px] text-slate-400">
          {copiedCell !== null && <span className="text-emerald-400">Copiado!</span>}
          {result && !error && (
            <span className="inline-flex items-center gap-1 font-mono">
              <Clock className="h-3 w-3" />
              {result.elapsedMs} ms
            </span>
          )}
        </div>
      </div>

      {/* Always-visible execution error banner (regardless of active tab) */}
      {error && (
        <div
          role="alert"
          className="mx-3 mt-3 rounded-lg border border-rose-500/40 bg-rose-950/50 px-3 py-2.5 text-xs text-rose-200 font-mono whitespace-pre-wrap"
        >
          {error}
        </div>
      )}

      {/* Content */}
      <div className="flex-1 overflow-auto p-3">
        {tab === 'result' && (
          <>
            {!result && !error && (
              <div className="h-full flex items-center justify-center text-xs text-slate-500 py-10">
                Execute um comando SQL para ver o resultado aqui.
              </div>
            )}

            {result && !result.isResultSet && (
              <div className="space-y-2">
                <div className="rounded-lg border border-emerald-500/30 bg-emerald-950/30 px-3.5 py-2.5 text-xs text-emerald-200 font-mono">
                  {result.message || `${result.rowsAffected} row(s) affected.`}
                </div>
                {result.dbmsOutput && (
                  <div className="rounded-lg border border-slate-800 bg-slate-950 p-3">
                    <div className="flex items-center justify-between mb-1.5">
                      <span className="text-[11px] font-semibold text-sky-300">DBMS_OUTPUT</span>
                      {result.dbmsOutputTruncated && (
                        <span className="text-[10px] text-amber-300">
                          Saída truncada (limite 500 linhas / 64 KB)
                        </span>
                      )}
                    </div>
                    <pre className="text-xs font-mono text-slate-200 whitespace-pre-wrap max-h-48 overflow-auto">
                      {result.dbmsOutput}
                    </pre>
                  </div>
                )}
              </div>
            )}

            {result && result.isResultSet && (
              <div className="space-y-2">
                <div className="sql-table-scroll overflow-x-auto rounded-lg border border-slate-800">
                  <table className="w-full text-left border-collapse text-xs font-mono">
                    <thead className="bg-slate-950 text-slate-300 sticky top-0">
                      <tr>
                        <th className="px-2.5 py-2 border-b border-slate-800 text-slate-500 w-10">#</th>
                        {(result.columns ?? []).map((col, idx) => (
                          <th
                            key={`${col.name}-${idx}`}
                            className="px-3 py-2 border-b border-slate-800 whitespace-nowrap"
                          >
                            <div>{col.name}</div>
                            <div className="text-[10px] font-normal text-slate-500">{col.type}</div>
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-slate-800/70">
                      {(result.rows ?? []).length === 0 ? (
                        <tr>
                          <td
                            colSpan={(result.columns?.length ?? 0) + 1}
                            className="px-3 py-6 text-center text-slate-500 font-sans"
                          >
                            Nenhuma linha retornada.
                          </td>
                        </tr>
                      ) : (
                        (result.rows ?? []).map((row, rIdx) => (
                          <tr key={rIdx} className="hover:bg-slate-800/40">
                            <td className="px-2.5 py-1.5 text-slate-500">
                              {(result.page - 1) * result.pageSize + rIdx + 1}
                            </td>
                            {row.map((cell, cIdx) => (
                              <td
                                key={cIdx}
                                onClick={() => copyValue(cell)}
                                title="Toque para copiar"
                                className="px-3 py-1.5 whitespace-nowrap max-w-[280px] truncate cursor-pointer text-slate-100"
                              >
                                {cell === null || cell === undefined ? (
                                  <span className="italic text-slate-500">NULL</span>
                                ) : (
                                  String(cell)
                                )}
                              </td>
                            ))}
                          </tr>
                        ))
                      )}
                    </tbody>
                  </table>
                </div>

                {/* Pagination bar */}
                <div className="flex items-center justify-between text-xs text-slate-400 pt-1">
                  <span>
                    Página <strong className="text-slate-200">{result.page}</strong> •{' '}
                    {result.rows?.length ?? 0} linha(s) exibida(s)
                    {result.hasMore ? ' (há mais registros)' : ''}
                  </span>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      disabled={busy || result.page <= 1}
                      onClick={() => onPageChange(result.page - 1)}
                      className="inline-flex items-center gap-1 rounded border border-slate-700 hover:bg-slate-800 disabled:opacity-35 px-2 py-1 text-xs text-slate-200 cursor-pointer"
                    >
                      <ChevronLeft className="h-3.5 w-3.5" />
                      Anterior
                    </button>
                    <button
                      type="button"
                      disabled={busy || !result.hasMore}
                      onClick={() => onPageChange(result.page + 1)}
                      className="inline-flex items-center gap-1 rounded border border-slate-700 hover:bg-slate-800 disabled:opacity-35 px-2 py-1 text-xs text-slate-200 cursor-pointer"
                    >
                      Próxima
                      <ChevronRight className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              </div>
            )}
          </>
        )}

        {tab === 'dbms' && (
          <div className="space-y-2">
            {result?.dbmsOutputTruncated && (
              <div className="flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
                <AlertTriangle className="h-4 w-4 text-amber-400 shrink-0" />
                <span>DBMS_OUTPUT truncado no limite de segurança (500 linhas / 64 KB).</span>
              </div>
            )}
            {result?.dbmsOutput ? (
              <pre className="rounded-lg border border-slate-800 bg-slate-950 p-3 text-xs font-mono text-slate-200 whitespace-pre-wrap overflow-auto">
                {result.dbmsOutput}
              </pre>
            ) : (
              <div className="text-xs text-slate-500 py-8 text-center">
                Nenhuma saída DBMS_OUTPUT na última execução.
              </div>
            )}
          </div>
        )}

        {tab === 'history' && (
          <div className="space-y-2">
            {history.length === 0 ? (
              <div className="text-xs text-slate-500 py-8 text-center">
                O histórico de execuções desta sessão aparecerá aqui.
              </div>
            ) : (
              history.map((h) => (
                <div
                  key={h.id}
                  onClick={() => onLoadHistorySql(h.sql)}
                  className="rounded-lg border border-slate-800 bg-slate-950/80 hover:border-slate-700 p-2.5 cursor-pointer space-y-1"
                >
                  <div className="flex items-center justify-between gap-2 text-[11px]">
                    <div className="flex items-center gap-1.5">
                      <span
                        className={`rounded px-1.5 py-0.5 font-bold ${
                          h.status === 'OK'
                            ? 'bg-emerald-500/15 text-emerald-300'
                            : h.status === 'BLOCKED'
                              ? 'bg-amber-500/15 text-amber-300'
                              : 'bg-rose-500/15 text-rose-300'
                        }`}
                      >
                        {h.status}
                      </span>
                      <span className="text-slate-300 font-medium">{h.connectionName}</span>
                      <span className="text-slate-500">({h.environment})</span>
                    </div>
                    <span className="text-slate-500 font-mono">
                      {new Date(h.timestamp).toLocaleTimeString('pt-BR')}
                      {h.elapsedMs !== undefined ? ` • ${h.elapsedMs}ms` : ''}
                    </span>
                  </div>
                  <pre className="text-[11px] font-mono text-slate-300 truncate">{h.sql}</pre>
                  {h.message && <p className="text-[11px] text-slate-400 truncate">{h.message}</p>}
                </div>
              ))
            )}
          </div>
        )}
      </div>
    </section>
  );
}
