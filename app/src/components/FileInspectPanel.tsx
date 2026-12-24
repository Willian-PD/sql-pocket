import {
  AlertTriangle,
  Ban,
  CheckCircle2,
  Code2,
  FastForward,
  FileCode2,
  Play,
  PlayCircle,
  X,
} from 'lucide-react';
import type { InspectedStatement, InspectionReport, RiskLevel } from '../types/core';

export type BatchStatementStatus = 'pending' | 'running' | 'ok' | 'error' | 'blocked';

interface Props {
  report: InspectionReport | null;
  stmtStatuses: Record<number, BatchStatementStatus>;
  remainingBatchCount: number;
  canExecute: boolean;
  busy: boolean;
  onClose: () => void;
  onLoadStatement: (sql: string) => void;
  onExecuteStatement: (stmt: InspectedStatement) => void;
  onExecuteAll: (statements: InspectedStatement[]) => void;
  onContinueBatch: () => void;
  onDiscardBatch: () => void;
}

const riskBadge: Record<RiskLevel, string> = {
  LOW: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30',
  MEDIUM: 'bg-amber-500/15 text-amber-300 border-amber-500/30',
  HIGH: 'bg-rose-500/20 text-rose-200 border-rose-500/50',
};

const statusBadge: Record<BatchStatementStatus, { label: string; cls: string }> = {
  pending: { label: 'Na fila', cls: 'bg-slate-800 text-slate-300' },
  running: { label: 'Executando...', cls: 'bg-sky-500/20 text-sky-200 animate-pulse' },
  ok: { label: 'Executado', cls: 'bg-emerald-500/20 text-emerald-300' },
  error: { label: 'Erro', cls: 'bg-rose-500/20 text-rose-200' },
  blocked: { label: 'Bloqueado PROD', cls: 'bg-amber-500/20 text-amber-200' },
};

export function FileInspectPanel({
  report,
  stmtStatuses,
  remainingBatchCount,
  canExecute,
  busy,
  onClose,
  onLoadStatement,
  onExecuteStatement,
  onExecuteAll,
  onContinueBatch,
  onDiscardBatch,
}: Props) {
  if (!report) return null;

  const executableStatements = report.statements.filter((s) => s.executable);

  return (
    <section className="rounded-xl border border-slate-800 bg-slate-900/90 overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 bg-slate-900 px-3.5 py-2.5">
        <div className="flex items-center gap-2 min-w-0">
          <FileCode2 className="h-4 w-4 text-sky-400 shrink-0" />
          <span className="text-xs font-bold text-slate-100 truncate">{report.filename}</span>
          <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px] font-mono text-slate-300">
            {report.encoding || 'n/a'}
          </span>
          {report.isSql ? (
            <span className="inline-flex items-center gap-1 rounded bg-emerald-500/15 border border-emerald-500/30 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-300">
              <CheckCircle2 className="h-3 w-3" />
              SQL ({report.statements.length})
            </span>
          ) : (
            <span className="inline-flex items-center gap-1 rounded bg-rose-500/20 border border-rose-500/40 px-1.5 py-0.5 text-[10px] font-semibold text-rose-200">
              <Ban className="h-3 w-3" />
              Não é SQL
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5 flex-wrap">
          {remainingBatchCount > 0 && (
            <>
              <button
                type="button"
                disabled={!canExecute || busy}
                onClick={onContinueBatch}
                className="inline-flex items-center gap-1 rounded-lg bg-amber-700 hover:bg-amber-600 disabled:opacity-40 px-2.5 py-1 text-[11px] font-bold text-white cursor-pointer"
              >
                <FastForward className="h-3.5 w-3.5" />
                Continuar lote ({remainingBatchCount} restante{remainingBatchCount > 1 ? 's' : ''})
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={onDiscardBatch}
                className="rounded-lg border border-slate-700 hover:bg-slate-800 px-2 py-1 text-[11px] text-slate-300 cursor-pointer"
              >
                Descartar fila
              </button>
            </>
          )}
          {report.isSql && executableStatements.length > 1 && remainingBatchCount === 0 && (
            <button
              type="button"
              disabled={!canExecute || busy}
              onClick={() => onExecuteAll(executableStatements)}
              className="inline-flex items-center gap-1 rounded-lg bg-sky-700 hover:bg-sky-600 disabled:opacity-40 px-2.5 py-1 text-[11px] font-bold text-white cursor-pointer"
            >
              <PlayCircle className="h-3.5 w-3.5" />
              Executar todos ({executableStatements.length})
            </button>
          )}
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:text-white hover:bg-slate-800 cursor-pointer"
            aria-label="Fechar painel de inspeção"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>

      <div className="p-3 space-y-2.5">
        {report.reason && (
          <p
            className={`text-xs rounded-lg px-3 py-2 border ${
              report.isSql
                ? 'bg-sky-500/10 border-sky-500/30 text-sky-200'
                : 'bg-rose-500/10 border-rose-500/30 text-rose-200'
            }`}
          >
            {report.reason}
          </p>
        )}

        {report.skippedDirectives && report.skippedDirectives.length > 0 && (
          <div className="rounded-lg bg-slate-950/70 border border-slate-800 px-3 py-2 text-[11px] text-slate-400">
            <strong className="text-slate-300">Diretivas SQL*Plus ignoradas:</strong>{' '}
            <span className="font-mono">{report.skippedDirectives.join(' • ')}</span>
          </div>
        )}

        {report.statements.length > 0 && (
          <div className="space-y-2 max-h-72 overflow-y-auto pr-1">
            {report.statements.map((st) => {
              const stStatus = stmtStatuses[st.index];
              return (
                <div
                  key={st.index}
                  className="rounded-lg border border-slate-800 bg-slate-950/80 p-2.5 space-y-2"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      <span className="font-mono text-[11px] text-slate-400">
                        #{st.index} (L{st.startLine}-L{st.endLine})
                      </span>
                      <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px] font-bold text-slate-200">
                        {st.kind}
                      </span>
                      <span className={`rounded border px-1.5 py-0.5 text-[10px] font-bold ${riskBadge[st.risk]}`}>
                        {st.risk}
                      </span>
                      {stStatus && (
                        <span className={`rounded px-1.5 py-0.5 text-[10px] font-semibold ${statusBadge[stStatus].cls}`}>
                          {statusBadge[stStatus].label}
                        </span>
                      )}
                      {!st.executable && (
                        <span className="rounded bg-rose-500/20 border border-rose-500/40 px-1.5 py-0.5 text-[10px] font-semibold text-rose-200">
                          Não executável diretamente
                        </span>
                      )}
                    </div>

                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() => onLoadStatement(st.sql)}
                        className="inline-flex items-center gap-1 rounded border border-slate-700 hover:bg-slate-800 px-2 py-1 text-[11px] text-slate-200 cursor-pointer"
                      >
                        <Code2 className="h-3 w-3" />
                        Editor
                      </button>
                      <button
                        type="button"
                        disabled={!canExecute || busy || !st.executable}
                        onClick={() => onExecuteStatement(st)}
                        className="inline-flex items-center gap-1 rounded bg-sky-700 hover:bg-sky-600 disabled:opacity-35 px-2 py-1 text-[11px] font-semibold text-white cursor-pointer"
                        title={
                          st.executable
                            ? 'Executar somente este comando'
                            : 'Reescreva no formato BEGIN ...; END; / antes de executar'
                        }
                      >
                        <Play className="h-3 w-3 fill-current" />
                        Rodar
                      </button>
                    </div>
                  </div>

                  <pre className="text-[11.5px] font-mono text-slate-200 overflow-x-auto whitespace-pre-wrap max-h-28">
                    {st.sql}
                  </pre>

                  {st.warnings && st.warnings.length > 0 && (
                    <div className="space-y-1">
                      {st.warnings.map((w, i) => (
                        <div
                          key={i}
                          className="flex items-start gap-1.5 text-[11px] text-amber-200 bg-amber-500/10 border border-amber-500/30 rounded px-2 py-1"
                        >
                          <AlertTriangle className="h-3.5 w-3.5 text-amber-400 shrink-0 mt-0.5" />
                          <span>{w}</span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </section>
  );
}
