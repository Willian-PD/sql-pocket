import { useEffect, useId, useRef, useState } from 'react';
import { KeyRound, Lock, Menu, Settings2, ShieldAlert } from 'lucide-react';
import { ActionDialog, type ActionDialogConfig } from './components/ActionDialog';
import { ConnectionsDrawer, type TestStatusMessage } from './components/ConnectionsDrawer';
import { FileInspectPanel, type BatchStatementStatus } from './components/FileInspectPanel';
import { HighRiskModal, type PendingHighRiskConfirmation } from './components/HighRiskModal';
import { ResultsPanel } from './components/ResultsPanel';
import { SqlEditor } from './components/SqlEditor';
import { TransactionBar } from './components/TransactionBar';
import { VaultLockScreen } from './components/VaultLockScreen';
import {
  decryptVault,
  encryptVault,
  MIN_MASTER_PASSWORD_LENGTH,
  parseVaultFile,
  saveLocalEnvelope,
} from './features/vault/crypto';
import { bridge, getSavedBridgeConfig, saveBridgeConfig } from './lib/bridge';
import {
  BridgeApiError,
  type ConnectionConfig,
  type HistoryEntry,
  type InspectedStatement,
  type InspectionReport,
  type QueryResult,
  type SavedScript,
  type SessionInfo,
  type VaultData,
} from './types/core';

const MAX_UPLOAD_FILE_BYTES = 10 * 1024 * 1024; // 10 MiB (mirrors core-go DefaultMaxInspectBytes)

type ToastKind = 'info' | 'success' | 'error';

interface ToastState {
  text: string;
  kind: ToastKind;
}

export function App() {
  const [vault, setVault] = useState<VaultData | null>(null);
  const [masterPassword, setMasterPassword] = useState<string>('');
  const [drawerOpen, setDrawerOpen] = useState(false);

  // Bridge daemon status & settings modal
  const [daemonOk, setDaemonOk] = useState<boolean | null>(null);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [bridgeBaseUrl, setBridgeBaseUrl] = useState(() => getSavedBridgeConfig().baseUrl);
  const [bridgeToken, setBridgeToken] = useState(() => getSavedBridgeConfig().token);

  // Active DB session & workspace state
  const [session, setSession] = useState<SessionInfo | null>(null);
  const [sqlText, setSqlText] = useState(
    'SELECT id, cliente, status, valor, criado_em\n  FROM pedidos\n ORDER BY id;',
  );
  const [lastExecutedSql, setLastExecutedSql] = useState<string>('');
  const [inspectReport, setInspectReport] = useState<InspectionReport | null>(null);
  const [stmtStatuses, setStmtStatuses] = useState<Record<number, BatchStatementStatus>>({});
  const [remainingBatch, setRemainingBatch] = useState<InspectedStatement[]>([]);
  const [result, setResult] = useState<QueryResult | null>(null);
  const [execError, setExecError] = useState<string | null>(null);
  const [toast, setToast] = useState<ToastState | null>(null);
  const [busy, setBusy] = useState(false);
  const [history, setHistory] = useState<HistoryEntry[]>([]);
  const [pendingHighRisk, setPendingHighRisk] = useState<PendingHighRiskConfirmation | null>(null);
  const [actionDialog, setActionDialog] = useState<ActionDialogConfig | null>(null);

  // Serialize PBKDF2 vault saves so rapid edits never overwrite out of order,
  // and guard with vaultEpochRef so locking never gets undone by an in-flight save (F2R2-MED-01).
  const saveQueueRef = useRef<Promise<void>>(Promise.resolve());
  const vaultEpochRef = useRef(0);
  const toastTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const settingsTitleId = useId();
  const baseUrlId = useId();
  const tokenId = useId();

  useEffect(() => {
    void checkDaemonHealth();
  }, []);

  useEffect(() => {
    if (!settingsOpen) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === 'Escape') setSettingsOpen(false);
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [settingsOpen]);

  async function checkDaemonHealth() {
    try {
      await bridge.health();
      setDaemonOk(true);
    } catch {
      setDaemonOk(false);
    }
  }

  function showToast(text: string, kind: ToastKind = 'info') {
    if (toastTimerRef.current) clearTimeout(toastTimerRef.current);
    setToast({ text, kind });
    toastTimerRef.current = setTimeout(() => {
      setToast(null);
    }, 3500);
  }

  function persistVault(next: VaultData, onSaved?: () => void) {
    const pw = masterPassword;
    if (!pw) return;
    const capturedEpoch = vaultEpochRef.current;
    saveQueueRef.current = saveQueueRef.current
      .catch(() => {})
      .then(async () => {
        if (vaultEpochRef.current !== capturedEpoch) return;
        try {
          const envelope = await encryptVault(next, pw, { allowLegacyLength: true });
          if (vaultEpochRef.current !== capturedEpoch) return;
          saveLocalEnvelope(envelope);
          setVault(next);
          onSaved?.();
        } catch (err) {
          if (vaultEpochRef.current !== capturedEpoch) return;
          const msg =
            err instanceof Error
              ? `Falha ao salvar no cofre local: ${err.message}`
              : 'Falha ao salvar no cofre local (verifique espaço em armazenamento).';
          setExecError(msg);
          showToast(msg, 'error');
        }
      });
  }

  // Instant lock: bump vaultEpochRef, clear all sensitive React state in the same frame, close session in background.
  function handleLockVault() {
    vaultEpochRef.current += 1;
    const sid = session?.sessionId;
    setVault(null);
    setMasterPassword('');
    setSession(null);
    setResult(null);
    setHistory([]);
    setInspectReport(null);
    setStmtStatuses({});
    setRemainingBatch([]);
    setExecError(null);
    setPendingHighRisk(null);
    setActionDialog(null);
    setLastExecutedSql('');
    setSqlText('');
    setDrawerOpen(false);
    if (sid) {
      void bridge.closeSession(sid).catch(() => {});
    }
  }

  function appendHistory(entry: Omit<HistoryEntry, 'id' | 'timestamp'>) {
    setHistory((prev) => [
      {
        ...entry,
        id: `${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
        timestamp: new Date().toISOString(),
      },
      ...prev.slice(0, 99),
    ]);
  }

  async function handleConnect(cfg: ConnectionConfig) {
    setExecError(null);
    setBusy(true);
    try {
      if (session) {
        await bridge.closeSession(session.sessionId).catch(() => {});
      }
      const info = await bridge.openSession(cfg);
      setSession(info);
      setResult(null);
      setRemainingBatch([]);
      setStmtStatuses({});
      showToast(`Conectado em ${info.connectionName} (${info.environment})`, 'success');
    } catch (err) {
      handleApiError(err);
    } finally {
      setBusy(false);
    }
  }

  async function handleTestConnection(cfg: ConnectionConfig): Promise<TestStatusMessage> {
    try {
      const res = await bridge.testConnection(cfg);
      return { ok: true, text: `Conexão OK em ${res.latencyMs} ms.` };
    } catch (err) {
      if (err instanceof BridgeApiError && err.code === 'UNAUTHORIZED') {
        setSettingsOpen(true);
        return {
          ok: false,
          text: 'Token da ponte local inválido ou ausente — configure no ícone de engrenagem.',
        };
      }
      return {
        ok: false,
        text: err instanceof Error ? `Falha: ${err.message}` : 'Erro ao testar conexão.',
      };
    }
  }

  function handleApiError(err: unknown) {
    if (err instanceof BridgeApiError) {
      if (err.code === 'UNAUTHORIZED') {
        setSettingsOpen(true);
        setExecError('Token X-SQLPocket-Token ausente ou inválido. Cole o token impresso pelo sqlpocketd.');
        return;
      }
      if (
        err.code === 'COMMIT_STATE_AMBIGUOUS' ||
        err.code === 'SESSION_NOT_FOUND' ||
        err.code === 'SESSION_CLOSED'
      ) {
        setSession(null);
      }
      setExecError(`[${err.code}] ${err.message}`);
      return;
    }
    setExecError(err instanceof Error ? err.message : 'Erro desconhecido.');
  }

  async function runSingleStatement(
    statementSql: string,
    page = 1,
    allowHighRisk = false,
    stmtIndex?: number,
  ): Promise<'ok' | 'blocked' | 'error'> {
    if (!session) {
      setExecError('Conecte-se a um banco antes de executar SQL.');
      return 'error';
    }
    setExecError(null);
    // Clear previous execution result immediately so stale green output never mixes with a new error (F2-ALTA-03).
    setResult(null);
    setBusy(true);
    if (stmtIndex !== undefined) {
      setStmtStatuses((prev) => ({ ...prev, [stmtIndex]: 'running' }));
    }

    try {
      const resp = await bridge.execute(session.sessionId, statementSql, {
        page,
        pageSize: 50,
        allowHighRisk,
      });
      setResult(resp.result);
      setLastExecutedSql(statementSql);
      setSession((prev) =>
        prev
          ? {
              ...prev,
              hasUncommittedChanges: resp.hasUncommittedChanges,
              pendingDmlCount: resp.pendingDmlCount,
            }
          : null,
      );
      if (stmtIndex !== undefined) {
        setStmtStatuses((prev) => ({ ...prev, [stmtIndex]: 'ok' }));
      }
      appendHistory({
        connectionName: session.connectionName,
        environment: session.environment,
        sql: statementSql,
        status: 'OK',
        elapsedMs: resp.result.elapsedMs,
        rowsAffected: resp.result.rowsAffected,
        message: resp.result.message,
      });
      return 'ok';
    } catch (err) {
      setResult(null);
      if (err instanceof BridgeApiError && err.code === 'HIGH_RISK_CONFIRMATION_REQUIRED') {
        if (stmtIndex !== undefined) {
          setStmtStatuses((prev) => ({ ...prev, [stmtIndex]: 'blocked' }));
        }
        setPendingHighRisk({
          sql: statementSql,
          stmtIndex,
          kind: err.details?.kind,
          risk: err.details?.risk,
          warnings: err.details?.warnings ?? [err.message],
          connectionName: session.connectionName,
        });
        appendHistory({
          connectionName: session.connectionName,
          environment: session.environment,
          sql: statementSql,
          status: 'BLOCKED',
          message: err.message,
        });
        return 'blocked';
      }
      if (stmtIndex !== undefined) {
        setStmtStatuses((prev) => ({ ...prev, [stmtIndex]: 'error' }));
      }
      if (err instanceof BridgeApiError && err.code === 'MULTIPLE_STATEMENTS_NOT_ALLOWED') {
        try {
          const rep = await bridge.inspectText(statementSql, 'editor.sql');
          setInspectReport(rep);
          setStmtStatuses({});
          setRemainingBatch([]);
        } catch {
          // ignore secondary error
        }
        setExecError(
          'Múltiplos comandos detectados no editor. Use o painel de inspeção acima para revisar e executar passo a passo.',
        );
        return 'error';
      }
      handleApiError(err);
      appendHistory({
        connectionName: session.connectionName,
        environment: session.environment,
        sql: statementSql,
        status: 'ERROR',
        message: err instanceof Error ? err.message : 'Erro',
      });
      return 'error';
    } finally {
      setBusy(false);
    }
  }

  async function runBatchQueue(queue: InspectedStatement[], resetAll: boolean) {
    if (resetAll) {
      const initial: Record<number, BatchStatementStatus> = {};
      for (const st of queue) initial[st.index] = 'pending';
      setStmtStatuses(initial);
    }
    setRemainingBatch([]);

    for (let i = 0; i < queue.length; i++) {
      const st = queue[i];
      const outcome = await runSingleStatement(st.sql, 1, false, st.index);
      if (outcome === 'blocked') {
        // Store remaining commands AFTER this blocked command; operator resumes manually after inspecting RowsAffected!
        setRemainingBatch(queue.slice(i + 1));
        showToast(
          `Lote pausado no comando #${st.index} para confirmação em PROD.`,
          'info',
        );
        return;
      }
      if (outcome === 'error') {
        setRemainingBatch([]);
        showToast(`Execução em lote interrompida no comando #${st.index}.`, 'error');
        return;
      }
    }
    showToast(`${queue.length} comando(s) executado(s) com sucesso.`, 'success');
  }

  async function handleUploadFile(file: File) {
    setExecError(null);
    if (file.size > MAX_UPLOAD_FILE_BYTES) {
      const mb = (file.size / (1024 * 1024)).toFixed(1);
      setExecError(`Arquivo "${file.name}" (${mb} MB) excede o limite máximo de 10 MB.`);
      return;
    }
    setBusy(true);
    try {
      const buf = await file.arrayBuffer();
      const report = await bridge.inspectFile(new Uint8Array(buf), file.name);
      setInspectReport(report);
      setStmtStatuses({});
      setRemainingBatch([]);
      if (report.isSql && report.statements.length === 1) {
        setSqlText(report.statements[0].sql);
      }
    } catch (err) {
      handleApiError(err);
    } finally {
      setBusy(false);
    }
  }

  async function handleInspectEditor() {
    setExecError(null);
    setBusy(true);
    try {
      const report = await bridge.inspectText(sqlText, 'editor.sql');
      setInspectReport(report);
      setStmtStatuses({});
      setRemainingBatch([]);
    } catch (err) {
      handleApiError(err);
    } finally {
      setBusy(false);
    }
  }

  async function executeCommit() {
    if (!session) return;
    setBusy(true);
    setExecError(null);
    try {
      await bridge.commit(session.sessionId);
      setSession((prev) =>
        prev ? { ...prev, hasUncommittedChanges: false, pendingDmlCount: 0 } : null,
      );
      setResult({
        isResultSet: false,
        rowsAffected: 0,
        hasMore: false,
        page: 1,
        pageSize: 50,
        elapsedMs: 0,
        message: 'Commit complete.',
        txReset: true,
      });
      showToast('COMMIT efetuado com sucesso.', 'success');
    } catch (err) {
      handleApiError(err);
    } finally {
      setBusy(false);
    }
  }

  function handleRequestCommit() {
    if (!session) return;
    if (session.environment === 'PROD') {
      setActionDialog({
        title: 'Confirmar COMMIT em PRODUÇÃO',
        description: `Deseja efetivar definitivamente ${session.pendingDmlCount || 'as'} alteração(ões) pendente(s) em "${session.connectionName}"?`,
        confirmLabel: 'Efetivar COMMIT',
        danger: true,
        onConfirm: () => executeCommit(),
      });
      return;
    }
    void executeCommit();
  }

  async function handleRollback() {
    if (!session) return;
    setBusy(true);
    setExecError(null);
    try {
      await bridge.rollback(session.sessionId);
      setSession((prev) =>
        prev ? { ...prev, hasUncommittedChanges: false, pendingDmlCount: 0 } : null,
      );
      setResult({
        isResultSet: false,
        rowsAffected: 0,
        hasMore: false,
        page: 1,
        pageSize: 50,
        elapsedMs: 0,
        message: 'Rollback complete — alterações descartadas.',
        txReset: true,
      });
      showToast('ROLLBACK efetuado — alterações descartadas.', 'info');
    } catch (err) {
      handleApiError(err);
    } finally {
      setBusy(false);
    }
  }

  async function handleCancel() {
    if (!session) return;
    try {
      await bridge.cancel(session.sessionId);
      showToast('Solicitação de cancelamento enviada.', 'info');
    } catch (err) {
      handleApiError(err);
    }
  }

  async function handlePing() {
    if (!session) return;
    try {
      await bridge.pingSession(session.sessionId);
      showToast('Sessão ativa (Ping OK).', 'success');
    } catch (err) {
      handleApiError(err);
    }
  }

  async function handleDisconnect() {
    if (!session) return;
    try {
      await bridge.closeSession(session.sessionId);
    } catch {
      // ignore
    }
    setSession(null);
    setRemainingBatch([]);
    setStmtStatuses({});
    showToast('Sessão encerrada com rollback defensivo.', 'info');
  }

  function handleRequestSaveScript() {
    if (!vault || !sqlText.trim()) return;
    setActionDialog({
      title: 'Salvar Script no Cofre',
      description: 'Este script será criptografado e salvo localmente no seu cofre.',
      confirmLabel: 'Salvar Script',
      input: {
        label: 'Nome do script',
        type: 'text',
        placeholder: 'Ex.: Ajustar pedidos pendentes',
        required: true,
      },
      onConfirm: (name) => {
        const trimmed = name.trim();
        if (!trimmed || !vault) return;
        const nextScript: SavedScript = {
          id: `scr-${Date.now()}`,
          name: trimmed,
          dialect: 'oracle',
          sql: sqlText,
          updatedAt: new Date().toISOString(),
        };
        persistVault({ ...vault, scripts: [nextScript, ...vault.scripts] }, () => {
          showToast(`Script "${nextScript.name}" salvo no cofre.`, 'success');
        });
      },
    });
  }

  async function handleExportVault() {
    if (!vault || !masterPassword) return;
    try {
      const envelope = await encryptVault(vault, masterPassword, { allowLegacyLength: true });
      const blob = new Blob([JSON.stringify(envelope, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `sqlpocket-${new Date().toISOString().slice(0, 10)}.vault`;
      a.click();
      URL.revokeObjectURL(url);
      showToast('Cofre criptografado (.vault) exportado.', 'success');
    } catch (err) {
      setExecError(err instanceof Error ? err.message : 'Erro ao exportar .vault.');
    }
  }

  async function handleImportVaultFile(file: File) {
    try {
      const text = await file.text();
      const envelope = parseVaultFile(text);
      setActionDialog({
        title: `Importar "${file.name}"`,
        description:
          'Digite a senha mestra do arquivo .vault importado. Seu cofre atual só será substituído se a senha for válida.',
        confirmLabel: 'Validar e Importar',
        input: {
          label: 'Senha mestra do arquivo .vault',
          type: 'password',
          placeholder: 'Digite a senha do arquivo importado...',
          required: true,
        },
        onConfirm: async (pw) => {
          try {
            const imported = await decryptVault(envelope, pw);
            persistVault(imported, () => {
              showToast(
                `Cofre importado (${imported.connections.length} conexões, ${imported.scripts.length} scripts).`,
                'success',
              );
            });
          } catch (err) {
            const msg = err instanceof Error ? err.message : 'Erro ao descriptografar .vault.';
            setExecError(msg);
            showToast(msg, 'error');
          }
        },
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Arquivo .vault inválido.';
      setExecError(msg);
      showToast(msg, 'error');
    }
  }

  if (!vault) {
    return (
      <VaultLockScreen
        onUnlocked={(unlocked, pw) => {
          vaultEpochRef.current += 1;
          setVault(unlocked);
          setMasterPassword(pw);
        }}
      />
    );
  }

  const isProd = session?.environment === 'PROD';
  const isLegacyShortPassword = masterPassword.length < MIN_MASTER_PASSWORD_LENGTH;

  return (
    <div className="h-full flex flex-col bg-slate-950 text-slate-100">
      {/* Top header with PROD danger stripe */}
      <header
        className={`shrink-0 border-b px-3 py-2.5 flex items-center justify-between gap-2 ${
          isProd ? 'border-rose-500/70 bg-rose-950/80' : 'border-slate-800 bg-slate-900'
        }`}
      >
        <div className="flex items-center gap-2 min-w-0">
          <button
            type="button"
            onClick={() => setDrawerOpen(true)}
            className="lg:hidden rounded-lg border border-slate-700 p-1.5 text-slate-200 hover:bg-slate-800 cursor-pointer"
            aria-label="Abrir conexões"
          >
            <Menu className="h-4 w-4" />
          </button>
          <span className="font-bold text-sm tracking-tight">SQL Pocket</span>
          {isProd && (
            <span className="inline-flex items-center gap-1 rounded-md bg-rose-600 px-2 py-0.5 text-[10px] font-extrabold text-white uppercase">
              <ShieldAlert className="h-3 w-3" />
              PRODUÇÃO
            </span>
          )}
        </div>

        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => {
              void checkDaemonHealth();
              setSettingsOpen(true);
            }}
            className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-[11px] font-medium cursor-pointer ${
              daemonOk
                ? 'border-emerald-500/40 bg-emerald-950/30 text-emerald-300'
                : 'border-rose-500/40 bg-rose-950/30 text-rose-300'
            }`}
            title="Configurar ponte local (sqlpocketd)"
          >
            <span className={`h-2 w-2 rounded-full ${daemonOk ? 'bg-emerald-400' : 'bg-rose-400'}`} />
            <span className="hidden sm:inline">{daemonOk ? 'core-go OK' : 'core-go offline'}</span>
            <Settings2 className="h-3.5 w-3.5" />
          </button>

          <button
            type="button"
            onClick={handleLockVault}
            className="rounded-lg border border-slate-700 hover:bg-slate-800 p-1.5 text-slate-300 cursor-pointer"
            title="Bloquear cofre (encerra sessão e limpa memória)"
            aria-label="Bloquear cofre"
          >
            <Lock className="h-3.5 w-3.5" />
          </button>
        </div>
      </header>

      {/* Main layout */}
      <div className="flex-1 flex min-h-0">
        <ConnectionsDrawer
          open={drawerOpen}
          onClose={() => setDrawerOpen(false)}
          connections={vault.connections}
          scripts={vault.scripts}
          activeConnectionId={session?.connectionId ?? null}
          onConnect={(c) => void handleConnect(c)}
          onTest={handleTestConnection}
          onSaveConnection={(cfg) => {
            const exists = vault.connections.some((x) => x.id === cfg.id);
            const nextConns = exists
              ? vault.connections.map((x) => (x.id === cfg.id ? cfg : x))
              : [...vault.connections, cfg];
            persistVault({ ...vault, connections: nextConns }, () => {
              showToast(`Conexão "${cfg.name}" salva no cofre.`, 'success');
            });
          }}
          onRequestDeleteConnection={(conn) => {
            const isActiveConn = session?.connectionId === conn.id;
            setActionDialog({
              title: `Remover conexão "${conn.name}"?`,
              description: isActiveConn
                ? 'Esta conexão está ativa no momento. Ao removê-la, a sessão será encerrada com ROLLBACK seguro e as credenciais serão apagadas do cofre.'
                : 'As credenciais desta conexão serão removidas permanentemente do cofre local.',
              confirmLabel: 'Remover Conexão',
              danger: true,
              onConfirm: async () => {
                if (isActiveConn && session) {
                  await bridge.closeSession(session.sessionId).catch(() => {});
                  setSession(null);
                  setRemainingBatch([]);
                  setStmtStatuses({});
                }
                persistVault(
                  { ...vault, connections: vault.connections.filter((x) => x.id !== conn.id) },
                  () => showToast(`Conexão "${conn.name}" removida.`, 'info'),
                );
              },
            });
          }}
          onImportConnections={(conns, warnings) => {
            if (conns.length > 0) {
              persistVault({ ...vault, connections: [...vault.connections, ...conns] }, () => {
                showToast(`${conns.length} conexão(ões) importada(s). ${warnings[0] ?? ''}`, 'success');
              });
            } else {
              showToast(warnings[0] ?? 'Nenhuma conexão importada.', 'info');
            }
          }}
          onSelectScript={(sc) => {
            setSqlText(sc.sql);
            showToast(`Script "${sc.name}" carregado.`, 'info');
          }}
          onRequestDeleteScript={(sc) => {
            setActionDialog({
              title: `Remover script "${sc.name}"?`,
              description: 'O script será apagado permanentemente do seu cofre local.',
              confirmLabel: 'Remover Script',
              danger: true,
              onConfirm: () => {
                persistVault(
                  { ...vault, scripts: vault.scripts.filter((x) => x.id !== sc.id) },
                  () => showToast(`Script "${sc.name}" removido.`, 'info'),
                );
              },
            });
          }}
          onExportVault={() => void handleExportVault()}
          onImportVaultFile={(f) => void handleImportVaultFile(f)}
        />

        <main className="flex-1 flex flex-col min-w-0 overflow-y-auto p-3 gap-3">
          {isLegacyShortPassword && (
            <div className="rounded-lg border border-amber-500/40 bg-amber-950/40 px-3 py-2 text-[11px] text-amber-200">
              Seu cofre usa uma senha mestra curta (&lt; {MIN_MASTER_PASSWORD_LENGTH} caracteres).
              Recomendamos exportar um backup e recriar com senha forte antes de guardar credenciais de produção.
            </div>
          )}

          <FileInspectPanel
            report={inspectReport}
            stmtStatuses={stmtStatuses}
            remainingBatchCount={remainingBatch.length}
            canExecute={Boolean(session)}
            busy={busy}
            onClose={() => {
              setInspectReport(null);
              setStmtStatuses({});
              setRemainingBatch([]);
            }}
            onLoadStatement={(s) => setSqlText(s)}
            onExecuteStatement={(st) => void runSingleStatement(st.sql, 1, false, st.index)}
            onExecuteAll={(sts) => void runBatchQueue(sts, true)}
            onContinueBatch={() => void runBatchQueue(remainingBatch, false)}
            onDiscardBatch={() => {
              setRemainingBatch([]);
              showToast('Fila restante do lote descartada.', 'info');
            }}
          />

          <SqlEditor
            value={sqlText}
            onChange={setSqlText}
            onExecute={() => void runSingleStatement(sqlText, 1, false)}
            onInspectEditor={() => void handleInspectEditor()}
            onUploadFile={(f) => void handleUploadFile(f)}
            onSaveScript={handleRequestSaveScript}
            canExecute={Boolean(session) && Boolean(sqlText.trim())}
            busy={busy}
          />

          <ResultsPanel
            result={result}
            error={execError}
            history={history}
            busy={busy}
            onPageChange={(nextPage) => {
              if (lastExecutedSql) {
                void runSingleStatement(lastExecutedSql, nextPage, false);
              }
            }}
            onLoadHistorySql={(s) => setSqlText(s)}
          />
        </main>
      </div>

      {/* Floating toast (always visible in viewport, zero layout shift — F2-ALTA-06) */}
      {toast && (
        <div
          role="status"
          aria-live="polite"
          className={`fixed bottom-16 right-4 z-40 max-w-sm rounded-xl border px-3.5 py-2.5 text-xs font-medium shadow-xl backdrop-blur ${
            toast.kind === 'success'
              ? 'border-emerald-500/50 bg-emerald-950/90 text-emerald-100'
              : toast.kind === 'error'
                ? 'border-rose-500/50 bg-rose-950/90 text-rose-100'
                : 'border-sky-500/50 bg-slate-900/95 text-sky-100'
          }`}
        >
          {toast.text}
        </div>
      )}

      {/* Sticky mobile-friendly Transaction Bar */}
      <TransactionBar
        session={session}
        busy={busy}
        onRequestCommit={handleRequestCommit}
        onRollback={() => void handleRollback()}
        onCancel={() => void handleCancel()}
        onPing={() => void handlePing()}
        onDisconnect={() => void handleDisconnect()}
      />

      {/* PROD High-Risk Confirmation Modal — runs ONLY confirmed command; canceling aborts remaining batch (F2R2-BAIXA-01) */}
      <HighRiskModal
        pending={pendingHighRisk}
        onCancel={() => {
          setPendingHighRisk(null);
          setRemainingBatch([]);
        }}
        onConfirm={() => {
          const target = pendingHighRisk;
          setPendingHighRisk(null);
          if (target) {
            void runSingleStatement(target.sql, 1, true, target.stmtIndex);
          }
        }}
      />

      {/* Generic Accessible ActionDialog (replaces all window.prompt / window.confirm) */}
      <ActionDialog config={actionDialog} onClose={() => setActionDialog(null)} />

      {/* Bridge Settings Modal */}
      {settingsOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/70 backdrop-blur-xs"
          role="dialog"
          aria-modal="true"
          aria-labelledby={settingsTitleId}
        >
          <form
            onSubmit={(e) => {
              e.preventDefault();
              saveBridgeConfig(bridgeBaseUrl, bridgeToken);
              bridge.configure(bridgeBaseUrl, bridgeToken);
              setSettingsOpen(false);
              void checkDaemonHealth();
              showToast('Configuração da ponte local salva.', 'success');
            }}
            className="w-full max-w-md rounded-2xl border border-slate-800 bg-slate-900 p-5 space-y-4"
          >
            <div className="flex items-center gap-2">
              <KeyRound className="h-5 w-5 text-sky-400" />
              <h2 id={settingsTitleId} className="text-sm font-bold text-slate-100">
                Conexão com a ponte local (core-go)
              </h2>
            </div>

            <div className="space-y-3 text-xs">
              <div>
                <label htmlFor={baseUrlId} className="block text-slate-400 mb-1">
                  URL da ponte (vazio usa o proxy Vite `/api`)
                </label>
                <input
                  id={baseUrlId}
                  name="bridgeBaseUrl"
                  autoComplete="off"
                  value={bridgeBaseUrl}
                  onChange={(e) => setBridgeBaseUrl(e.target.value)}
                  placeholder="vazio (recomendado no Vite) ou http://127.0.0.1:47123"
                  className="w-full rounded-lg bg-slate-950 border border-slate-700 px-3 py-2 text-slate-100 font-mono"
                />
              </div>

              <div>
                <label htmlFor={tokenId} className="block text-slate-400 mb-1">
                  Token de autenticação (<code>X-SQLPocket-Token</code>)
                </label>
                <input
                  id={tokenId}
                  name="bridgeToken"
                  type="password"
                  autoComplete="off"
                  value={bridgeToken}
                  onChange={(e) => setBridgeToken(e.target.value)}
                  placeholder="Cole o token exibido ao iniciar sqlpocketd"
                  className="w-full rounded-lg bg-slate-950 border border-slate-700 px-3 py-2 text-slate-100 font-mono"
                />
              </div>
            </div>

            <div className="flex items-center justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={() => setSettingsOpen(false)}
                className="rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-300 hover:bg-slate-800 cursor-pointer"
              >
                Fechar
              </button>
              <button
                type="submit"
                className="rounded-lg bg-sky-700 hover:bg-sky-600 px-4 py-1.5 text-xs font-bold text-white cursor-pointer"
              >
                Salvar
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
}
export default App;
