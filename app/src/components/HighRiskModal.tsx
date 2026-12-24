import { useEffect, useId, useState } from 'react';
import { AlertTriangle, ShieldAlert, X } from 'lucide-react';
import type { RiskLevel, StatementKind } from '../types/core';

export interface PendingHighRiskConfirmation {
  sql: string;
  stmtIndex?: number;
  kind?: StatementKind;
  risk?: RiskLevel;
  warnings: string[];
  connectionName: string;
}

interface Props {
  pending: PendingHighRiskConfirmation | null;
  onCancel: () => void;
  onConfirm: () => void;
}

export function HighRiskModal({ pending, onCancel, onConfirm }: Props) {
  const [ack, setAck] = useState(false);
  const titleId = useId();
  const ackId = useId();

  // Always reset checkbox when pending changes (closing via Escape, lock, or session switch).
  useEffect(() => {
    setAck(false);
  }, [pending]);

  useEffect(() => {
    if (!pending) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        onCancel();
      }
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [pending, onCancel]);

  if (!pending) return null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/75 backdrop-blur-sm"
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
    >
      <div className="w-full max-w-lg rounded-2xl border-2 border-rose-500/70 bg-slate-900 shadow-2xl overflow-hidden">
        <div className="flex items-center justify-between bg-rose-950/80 border-b border-rose-500/40 px-4 py-3">
          <div className="flex items-center gap-2 text-rose-200">
            <ShieldAlert className="h-5 w-5 text-rose-400 shrink-0" />
            <h2 id={titleId} className="font-bold text-sm">
              Confirmação Obrigatória em PROD
            </h2>
          </div>
          <button
            type="button"
            onClick={onCancel}
            className="text-rose-300 hover:text-white cursor-pointer"
            aria-label="Fechar"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="p-4 space-y-3">
          <p className="text-xs text-slate-300">
            O motor <code className="text-rose-300">core-go</code> bloqueou a execução automática na conexão{' '}
            <strong className="text-white">{pending.connectionName}</strong> ({pending.kind ?? 'SQL'} / risco{' '}
            <span className="text-rose-400 font-semibold">{pending.risk ?? 'HIGH'}</span>):
          </p>

          <ul className="space-y-1.5">
            {pending.warnings.map((w, idx) => (
              <li
                key={idx}
                className="flex items-start gap-2 rounded-lg bg-rose-500/10 border border-rose-500/30 px-3 py-2 text-xs text-rose-200"
              >
                <AlertTriangle className="h-4 w-4 text-rose-400 shrink-0 mt-0.5" />
                <span>{w}</span>
              </li>
            ))}
          </ul>

          <pre className="max-h-40 overflow-auto rounded-lg bg-slate-950 border border-slate-800 p-3 text-xs text-slate-200 font-mono whitespace-pre-wrap">
            {pending.sql}
          </pre>

          <label htmlFor={ackId} className="flex items-start gap-2.5 text-xs text-slate-200 cursor-pointer pt-1">
            <input
              id={ackId}
              name="highRiskAck"
              type="checkbox"
              checked={ack}
              onChange={(e) => setAck(e.target.checked)}
              className="mt-0.5 h-4 w-4 rounded accent-rose-500"
            />
            <span>
              Revisei o comando acima e confirmo que desejo executá-lo em <strong>PRODUÇÃO</strong>.
            </span>
          </label>
        </div>

        <div className="flex items-center justify-end gap-2 bg-slate-950/70 border-t border-slate-800 px-4 py-3">
          <button
            type="button"
            onClick={onCancel}
            className="rounded-lg border border-slate-700 px-3.5 py-2 text-xs font-medium text-slate-200 hover:bg-slate-800 cursor-pointer"
          >
            Cancelar
          </button>
          <button
            type="button"
            disabled={!ack}
            onClick={onConfirm}
            className="rounded-lg bg-rose-600 hover:bg-rose-500 disabled:opacity-40 px-4 py-2 text-xs font-bold text-white transition cursor-pointer"
          >
            Executar em PROD
          </button>
        </div>
      </div>
    </div>
  );
}
