import { Check, OctagonX, RefreshCw, RotateCcw, Unplug } from 'lucide-react';
import type { SessionInfo } from '../types/core';

interface Props {
  session: SessionInfo | null;
  busy: boolean;
  onRequestCommit: () => void;
  onRollback: () => void;
  onCancel: () => void;
  onPing: () => void;
  onDisconnect: () => void;
}

const envStyles = {
  DEV: 'border-emerald-500/40 bg-emerald-950/40 text-emerald-300',
  HML: 'border-amber-500/40 bg-amber-950/40 text-amber-300',
  PROD: 'border-rose-500/60 bg-rose-950/60 text-rose-200',
};

export function TransactionBar({
  session,
  busy,
  onRequestCommit,
  onRollback,
  onCancel,
  onPing,
  onDisconnect,
}: Props) {
  if (!session) {
    return (
      <footer className="sticky bottom-0 z-20 border-t border-slate-800 bg-slate-900/95 backdrop-blur px-3 py-2.5 text-xs text-slate-400 flex items-center justify-between">
        <span>Nenhuma sessão ativa — selecione uma conexão para começar.</span>
        <span className="font-mono text-[11px] text-slate-500">AutoCommit: OFF</span>
      </footer>
    );
  }

  const isProd = session.environment === 'PROD';

  return (
    <footer
      className={`sticky bottom-0 z-20 border-t backdrop-blur px-3 py-2.5 flex flex-wrap items-center justify-between gap-2 ${
        isProd ? 'border-rose-500/60 bg-rose-950/90' : 'border-slate-800 bg-slate-900/95'
      }`}
    >
      <div className="flex items-center gap-2 min-w-0">
        <span
          className={`shrink-0 rounded-md border px-2 py-0.5 text-[11px] font-bold tracking-wide ${envStyles[session.environment]}`}
        >
          {session.environment}
        </span>
        <span className="text-xs font-semibold text-slate-100 truncate max-w-[160px] sm:max-w-xs">
          {session.connectionName}
        </span>
        {session.hasUncommittedChanges ? (
          <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/20 border border-amber-500/40 px-2 py-0.5 text-[11px] font-semibold text-amber-200">
            <span className="h-1.5 w-1.5 rounded-full bg-amber-400 animate-pulse" />
            {session.pendingDmlCount > 0
              ? `${session.pendingDmlCount} alteração(ões) pendente(s)`
              : 'Transação ativa'}
          </span>
        ) : (
          <span className="hidden sm:inline text-[11px] text-slate-400">Sem pendências</span>
        )}
      </div>

      <div className="flex items-center gap-1.5 ml-auto">
        {busy ? (
          <button
            type="button"
            onClick={onCancel}
            className="inline-flex items-center gap-1.5 rounded-lg bg-rose-600 hover:bg-rose-500 px-3 py-1.5 text-xs font-bold text-white cursor-pointer"
          >
            <OctagonX className="h-3.5 w-3.5" />
            Cancelar Query
          </button>
        ) : (
          <>
            <button
              type="button"
              onClick={onRequestCommit}
              disabled={!session.hasUncommittedChanges}
              className="inline-flex items-center gap-1 rounded-lg bg-emerald-700 hover:bg-emerald-600 disabled:opacity-35 px-3 py-1.5 text-xs font-bold text-white transition cursor-pointer"
              title="Efetivar alterações (COMMIT)"
            >
              <Check className="h-3.5 w-3.5" />
              COMMIT
            </button>
            <button
              type="button"
              onClick={onRollback}
              disabled={!session.hasUncommittedChanges}
              className="inline-flex items-center gap-1 rounded-lg bg-amber-700 hover:bg-amber-600 disabled:opacity-35 px-3 py-1.5 text-xs font-bold text-white transition cursor-pointer"
              title="Desfazer alterações (ROLLBACK)"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              ROLLBACK
            </button>
            <button
              type="button"
              onClick={onPing}
              className="rounded-lg border border-slate-700 hover:bg-slate-800 p-1.5 text-slate-300 cursor-pointer"
              title="Testar sessão (Ping / VPN)"
              aria-label="Testar sessão (Ping)"
            >
              <RefreshCw className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={onDisconnect}
              className="rounded-lg border border-slate-700 hover:border-rose-500/50 hover:text-rose-300 p-1.5 text-slate-300 cursor-pointer"
              title="Desconectar sessão (faz ROLLBACK seguro)"
              aria-label="Desconectar sessão"
            >
              <Unplug className="h-3.5 w-3.5" />
            </button>
          </>
        )}
      </div>
    </footer>
  );
}
