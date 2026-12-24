import { useId, useRef, useState } from 'react';
import { KeyRound, Lock, ShieldCheck, Upload, X } from 'lucide-react';
import {
  createEmptyVault,
  decryptVault,
  encryptVault,
  loadLocalEnvelope,
  MIN_MASTER_PASSWORD_LENGTH,
  parseVaultFile,
  saveLocalEnvelope,
  type EncryptedVaultEnvelope,
} from '../features/vault/crypto';
import type { VaultData } from '../types/core';
import { ActionDialog, type ActionDialogConfig } from './ActionDialog';

interface Props {
  onUnlocked: (vault: VaultData, masterPassword: string) => void;
}

export function VaultLockScreen({ onUnlocked }: Props) {
  const existing = loadLocalEnvelope();
  const [mode, setMode] = useState<'unlock' | 'create'>(existing ? 'unlock' : 'create');
  const [password, setPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [pendingImport, setPendingImport] = useState<{
    filename: string;
    envelope: EncryptedVaultEnvelope;
  } | null>(null);
  const [dialog, setDialog] = useState<ActionDialogConfig | null>(null);

  const fileRef = useRef<HTMLInputElement>(null);
  const pwId = useId();
  const confirmId = useId();

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      if (pendingImport) {
        // Validate password BEFORE overwriting localStorage (F2-CRIT-02).
        const data = await decryptVault(pendingImport.envelope, password);
        saveLocalEnvelope(pendingImport.envelope);
        onUnlocked(data, password);
        return;
      }

      if (mode === 'create') {
        if (password.length < MIN_MASTER_PASSWORD_LENGTH) {
          throw new Error(
            `Use uma senha mestra com pelo menos ${MIN_MASTER_PASSWORD_LENGTH} caracteres.`,
          );
        }
        if (password !== confirm) {
          throw new Error('As senhas não conferem.');
        }
        const initial = createEmptyVault();
        const envelope = await encryptVault(initial, password);
        saveLocalEnvelope(envelope);
        onUnlocked(initial, password);
      } else {
        const envelope = loadLocalEnvelope();
        if (!envelope) {
          setMode('create');
          return;
        }
        const data = await decryptVault(envelope, password);
        onUnlocked(data, password);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Erro ao abrir o cofre.');
    } finally {
      setBusy(false);
    }
  }

  async function handleImportVault(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    setError(null);
    try {
      const text = await file.text();
      const envelope = parseVaultFile(text);
      // Keep in temporary state ONLY until password is validated!
      setPendingImport({ filename: file.name, envelope });
      setMode('unlock');
      setPassword('');
      setConfirm('');
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Arquivo .vault inválido.');
    } finally {
      e.target.value = '';
    }
  }

  const strengthLabel =
    password.length === 0
      ? null
      : password.length < MIN_MASTER_PASSWORD_LENGTH
        ? { text: `Mínimo ${MIN_MASTER_PASSWORD_LENGTH} caracteres`, cls: 'text-rose-400' }
        : password.length < 12
          ? { text: 'Força média (recomendável 12+ caracteres)', cls: 'text-amber-300' }
          : { text: 'Senha forte', cls: 'text-emerald-400' };

  return (
    <div className="min-h-full flex items-center justify-center p-4 bg-slate-950">
      <div className="w-full max-w-md rounded-2xl border border-slate-800 bg-slate-900/90 p-6 shadow-2xl">
        <div className="flex items-center gap-3 mb-5">
          <div className="h-11 w-11 rounded-xl bg-sky-500/15 border border-sky-500/30 flex items-center justify-center text-sky-400">
            <ShieldCheck className="h-6 w-6" />
          </div>
          <div>
            <h1 className="text-lg font-bold text-slate-100">SQL Pocket</h1>
            <p className="text-xs text-slate-400">
              Cofre local criptografado (AES-256-GCM) • Zero nuvem
            </p>
          </div>
        </div>

        {pendingImport && (
          <div className="mb-4 rounded-lg border border-sky-500/40 bg-sky-950/60 px-3 py-2.5 text-xs text-sky-200 flex items-start justify-between gap-2">
            <div>
              <strong>Importação pendente:</strong>{' '}
              <span className="font-mono">{pendingImport.filename}</span>
              <p className="text-[11px] text-sky-300/80 mt-0.5">
                Digite a senha mestra deste arquivo para validá-lo. Seu cofre atual permanece intacto
                até a validação.
              </p>
            </div>
            <button
              type="button"
              onClick={() => {
                setPendingImport(null);
                setPassword('');
                setError(null);
              }}
              className="text-sky-300 hover:text-white cursor-pointer shrink-0"
              aria-label="Cancelar importação"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        )}

        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-4">
          <div>
            <label htmlFor={pwId} className="block text-xs font-medium text-slate-300 mb-1.5">
              {pendingImport
                ? 'Senha Mestra do Arquivo .vault'
                : mode === 'create'
                  ? 'Crie sua Senha Mestra'
                  : 'Senha Mestra do Cofre'}
            </label>
            <div className="relative">
              <KeyRound className="h-4 w-4 text-slate-500 absolute left-3 top-1/2 -translate-y-1/2" />
              <input
                id={pwId}
                name="masterPassword"
                type="password"
                autoFocus
                required
                autoComplete={mode === 'create' && !pendingImport ? 'new-password' : 'current-password'}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="Digite a senha mestra..."
                className="w-full rounded-lg bg-slate-950 border border-slate-700 pl-9 pr-3 py-2.5 text-sm text-slate-100 placeholder:text-slate-500 focus:outline-none focus:border-sky-500"
              />
            </div>
            {mode === 'create' && !pendingImport && strengthLabel && (
              <p className={`mt-1 text-[11px] ${strengthLabel.cls}`}>{strengthLabel.text}</p>
            )}
          </div>

          {mode === 'create' && !pendingImport && (
            <div>
              <label htmlFor={confirmId} className="block text-xs font-medium text-slate-300 mb-1.5">
                Confirmar Senha Mestra
              </label>
              <input
                id={confirmId}
                name="confirmMasterPassword"
                type="password"
                required
                autoComplete="new-password"
                value={confirm}
                onChange={(e) => setConfirm(e.target.value)}
                placeholder="Repita a senha mestra..."
                className="w-full rounded-lg bg-slate-950 border border-slate-700 px-3 py-2.5 text-sm text-slate-100 placeholder:text-slate-500 focus:outline-none focus:border-sky-500"
              />
            </div>
          )}

          {error && (
            <div
              role="alert"
              className="rounded-lg border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs text-rose-200"
            >
              {error}
            </div>
          )}

          <button
            type="submit"
            disabled={busy}
            className="w-full flex items-center justify-center gap-2 rounded-lg bg-sky-700 hover:bg-sky-600 disabled:opacity-50 py-2.5 text-sm font-semibold text-white transition cursor-pointer"
          >
            <Lock className="h-4 w-4" />
            {busy
              ? 'Derivando chave...'
              : pendingImport
                ? 'Validar e Aplicar .vault'
                : mode === 'create'
                  ? 'Criar Cofre Local'
                  : 'Desbloquear Cofre'}
          </button>
        </form>

        <div className="mt-5 pt-4 border-t border-slate-800 flex items-center justify-between gap-2">
          <button
            type="button"
            onClick={() => fileRef.current?.click()}
            className="inline-flex items-center gap-1.5 text-xs text-slate-300 hover:text-sky-400 transition cursor-pointer"
          >
            <Upload className="h-3.5 w-3.5" />
            Importar arquivo .vault
          </button>
          <input
            ref={fileRef}
            type="file"
            accept=".vault,.json"
            onChange={(e) => void handleImportVault(e)}
            className="hidden"
          />

          {mode === 'unlock' && !pendingImport && (
            <button
              type="button"
              onClick={() =>
                setDialog({
                  title: 'Resetar Cofre Local?',
                  description:
                    'Criar um novo cofre substituirá permanentemente todas as conexões e scripts salvos neste aparelho se você não tiver um backup .vault.',
                  confirmLabel: 'Sim, criar novo cofre',
                  danger: true,
                  onConfirm: () => {
                    setMode('create');
                    setPassword('');
                    setConfirm('');
                    setError(null);
                  },
                })
              }
              className="text-xs text-slate-500 hover:text-rose-400 transition cursor-pointer"
            >
              Resetar cofre
            </button>
          )}
        </div>
      </div>

      <ActionDialog config={dialog} onClose={() => setDialog(null)} />
    </div>
  );
}
