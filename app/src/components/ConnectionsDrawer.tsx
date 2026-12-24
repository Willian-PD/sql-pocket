import { useId, useRef, useState } from 'react';
import {
  BookMarked,
  Database,
  Download,
  FileUp,
  Pencil,
  Plug,
  Plus,
  RefreshCw,
  Trash2,
  Upload,
  Wifi,
  X,
} from 'lucide-react';
import { importOracleConnections } from '../features/connections/sqlDevImporter';
import type { ConnectionConfig, Environment, SavedScript } from '../types/core';

export interface TestStatusMessage {
  ok: boolean;
  text: string;
}

interface Props {
  open: boolean;
  onClose: () => void;
  connections: ConnectionConfig[];
  scripts: SavedScript[];
  activeConnectionId: string | null;
  onConnect: (cfg: ConnectionConfig) => void;
  onTest: (cfg: ConnectionConfig) => Promise<TestStatusMessage>;
  onSaveConnection: (cfg: ConnectionConfig) => void;
  onRequestDeleteConnection: (cfg: ConnectionConfig) => void;
  onImportConnections: (conns: ConnectionConfig[], warnings: string[]) => void;
  onSelectScript: (script: SavedScript) => void;
  onRequestDeleteScript: (script: SavedScript) => void;
  onExportVault: () => void;
  onImportVaultFile: (file: File) => void;
}

const emptyConn = (): ConnectionConfig => ({
  id: '',
  name: '',
  dialect: 'oracle',
  environment: 'DEV',
  host: '127.0.0.1',
  port: 1521,
  serviceName: 'FREEPDB1',
  sid: '',
  username: '',
  password: '',
  ssl: false,
  timeoutSec: 15,
});

const envPill: Record<Environment, string> = {
  DEV: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30',
  HML: 'bg-amber-500/15 text-amber-300 border-amber-500/30',
  PROD: 'bg-rose-500/20 text-rose-200 border-rose-500/50',
};

function statusBannerClass(status: TestStatusMessage): string {
  return status.ok
    ? 'rounded-lg border border-emerald-500/40 bg-emerald-950/50 px-3 py-2 text-[11px] text-emerald-200'
    : 'rounded-lg border border-rose-500/40 bg-rose-950/50 px-3 py-2 text-[11px] text-rose-200';
}

export function ConnectionsDrawer({
  open,
  onClose,
  connections,
  scripts,
  activeConnectionId,
  onConnect,
  onTest,
  onSaveConnection,
  onRequestDeleteConnection,
  onImportConnections,
  onSelectScript,
  onRequestDeleteScript,
  onExportVault,
  onImportVaultFile,
}: Props) {
  const [section, setSection] = useState<'connections' | 'scripts'>('connections');
  const [editing, setEditing] = useState<ConnectionConfig | null>(null);
  const [idType, setIdType] = useState<'serviceName' | 'sid'>('serviceName');
  // Separate list and form test banners so canceled form errors never leak onto the list (F2-ALTA-05).
  const [listTestStatus, setListTestStatus] = useState<TestStatusMessage | null>(null);
  const [formTestStatus, setFormTestStatus] = useState<TestStatusMessage | null>(null);
  const [testingId, setTestingId] = useState<string | null>(null);

  const sqlDevInputRef = useRef<HTMLInputElement>(null);
  const vaultInputRef = useRef<HTMLInputElement>(null);

  const formUid = useId();
  const fId = (suffix: string) => `${formUid}-${suffix}`;

  function startNew() {
    setEditing(emptyConn());
    setIdType('serviceName');
    setFormTestStatus(null);
  }

  function startEdit(c: ConnectionConfig) {
    setEditing({ ...c });
    setIdType(c.sid && !c.serviceName ? 'sid' : 'serviceName');
    setFormTestStatus(null);
  }

  function cancelForm() {
    setEditing(null);
    setFormTestStatus(null);
  }

  function handleSaveForm(e: React.FormEvent) {
    e.preventDefault();
    if (!editing) return;
    const cleaned: ConnectionConfig = {
      ...editing,
      id: editing.id || `conn-${Date.now()}`,
      name: editing.name.trim() || `${editing.host}:${editing.port}`,
      host: editing.host.trim(),
      port: Number(editing.port) || 1521,
      serviceName: idType === 'serviceName' ? editing.serviceName?.trim() : undefined,
      sid: idType === 'sid' ? editing.sid?.trim() : undefined,
      username: editing.username.trim(),
      timeoutSec: Number(editing.timeoutSec) || 15,
    };
    onSaveConnection(cleaned);
    setEditing(null);
    setFormTestStatus(null);
  }

  async function runTest(c: ConnectionConfig, target: 'list' | 'form') {
    setTestingId(target === 'form' ? 'editing' : c.id);
    if (target === 'form') setFormTestStatus(null);
    else setListTestStatus(null);
    const res = await onTest(c);
    if (target === 'form') setFormTestStatus(res);
    else setListTestStatus(res);
    setTestingId(null);
  }

  async function handleSqlDevFile(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    const text = await file.text();
    const res = importOracleConnections(text, file.name);
    onImportConnections(res.connections, res.warnings);
    e.target.value = '';
  }

  const content = (
    <div className="flex flex-col h-full bg-slate-900 border-r border-slate-800 w-80 max-w-[90vw]">
      <div className="flex items-center justify-between px-3.5 py-3 border-b border-slate-800">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setSection('connections')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-semibold cursor-pointer ${
              section === 'connections' ? 'bg-slate-800 text-sky-300' : 'text-slate-400 hover:text-white'
            }`}
          >
            <Database className="h-3.5 w-3.5" />
            Conexões ({connections.length})
          </button>
          <button
            type="button"
            onClick={() => setSection('scripts')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-semibold cursor-pointer ${
              section === 'scripts' ? 'bg-slate-800 text-sky-300' : 'text-slate-400 hover:text-white'
            }`}
          >
            <BookMarked className="h-3.5 w-3.5" />
            Scripts ({scripts.length})
          </button>
        </div>
        <button
          type="button"
          onClick={onClose}
          className="lg:hidden rounded p-1 text-slate-400 hover:text-white cursor-pointer"
          aria-label="Fechar menu"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      {/* Body */}
      <div className="flex-1 overflow-y-auto p-3 space-y-2.5">
        {section === 'connections' && !editing && (
          <>
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={startNew}
                className="flex-1 inline-flex items-center justify-center gap-1.5 rounded-lg bg-sky-700 hover:bg-sky-600 px-3 py-2 text-xs font-bold text-white cursor-pointer"
              >
                <Plus className="h-3.5 w-3.5" />
                Nova Conexão
              </button>
              <button
                type="button"
                onClick={() => sqlDevInputRef.current?.click()}
                className="inline-flex items-center gap-1 rounded-lg border border-slate-700 hover:bg-slate-800 px-2.5 py-2 text-xs text-slate-200 cursor-pointer"
                title="Importar connections.json do SQL Developer ou tnsnames.ora"
              >
                <FileUp className="h-3.5 w-3.5 text-amber-400" />
                SQL Dev
              </button>
              <input
                ref={sqlDevInputRef}
                type="file"
                aria-label="Importar arquivo do SQL Developer ou tnsnames.ora"
                accept=".json,.ora,.txt"
                onChange={(e) => void handleSqlDevFile(e)}
                className="hidden"
              />
            </div>

            {listTestStatus && (
              <div role="status" className={statusBannerClass(listTestStatus)}>
                {listTestStatus.text}
              </div>
            )}

            {connections.length === 0 ? (
              <p className="text-xs text-slate-500 text-center py-6">
                Nenhuma conexão cadastrada. Clique em "Nova Conexão" ou importe do SQL Developer.
              </p>
            ) : (
              <div className="space-y-2">
                {connections.map((c) => {
                  const isActive = c.id === activeConnectionId;
                  return (
                    <div
                      key={c.id}
                      className={`rounded-xl border p-2.5 space-y-2 transition ${
                        isActive
                          ? 'border-sky-500/60 bg-sky-950/30'
                          : 'border-slate-800 bg-slate-950/70 hover:border-slate-700'
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5">
                            <span className={`rounded border px-1.5 py-0.5 text-[10px] font-bold ${envPill[c.environment]}`}>
                              {c.environment}
                            </span>
                            <span className="text-xs font-semibold text-slate-100 truncate">{c.name}</span>
                            {isActive && (
                              <span className="rounded bg-sky-500/20 border border-sky-500/40 px-1.5 py-0.5 text-[9px] font-bold text-sky-300 uppercase">
                                Ativa
                              </span>
                            )}
                          </div>
                          <p className="text-[11px] font-mono text-slate-400 truncate mt-1">
                            {c.username || '(sem user)'}@{c.host}:{c.port}/{c.serviceName || c.sid}
                          </p>
                        </div>
                      </div>

                      <div className="flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => {
                            onConnect(c);
                            onClose();
                          }}
                          className={`flex-1 inline-flex items-center justify-center gap-1 rounded-lg px-2.5 py-1.5 text-[11px] font-bold text-white cursor-pointer ${
                            isActive
                              ? 'bg-sky-700 hover:bg-sky-600'
                              : 'bg-emerald-700 hover:bg-emerald-600'
                          }`}
                        >
                          {isActive ? <RefreshCw className="h-3 w-3" /> : <Plug className="h-3 w-3" />}
                          {isActive ? 'Reconectar' : 'Conectar'}
                        </button>
                        <button
                          type="button"
                          disabled={testingId === c.id}
                          onClick={() => void runTest(c, 'list')}
                          className="rounded-lg border border-slate-700 hover:bg-slate-800 px-2 py-1.5 text-[11px] text-slate-300 cursor-pointer"
                          title="Testar conectividade"
                          aria-label={`Testar conexão ${c.name}`}
                        >
                          <Wifi className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => startEdit(c)}
                          className="rounded-lg border border-slate-700 hover:bg-slate-800 p-1.5 text-slate-300 cursor-pointer"
                          title="Editar"
                          aria-label={`Editar conexão ${c.name}`}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => onRequestDeleteConnection(c)}
                          className="rounded-lg border border-slate-700 hover:border-rose-500/50 hover:text-rose-300 p-1.5 text-slate-400 cursor-pointer"
                          title="Remover"
                          aria-label={`Remover conexão ${c.name}`}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </>
        )}

        {section === 'connections' && editing && (
          <form onSubmit={handleSaveForm} className="space-y-2.5 text-xs">
            <div className="flex items-center justify-between">
              <strong className="text-slate-200">
                {editing.id ? 'Editar Conexão' : 'Nova Conexão Oracle'}
              </strong>
              <button
                type="button"
                onClick={cancelForm}
                className="text-slate-400 hover:text-white cursor-pointer"
              >
                Voltar
              </button>
            </div>

            <div>
              <label htmlFor={fId('name')} className="block text-[11px] text-slate-400 mb-1">
                Nome
              </label>
              <input
                id={fId('name')}
                name="connName"
                required
                autoComplete="off"
                value={editing.name}
                onChange={(e) => setEditing({ ...editing, name: e.target.value })}
                placeholder="Ex.: ERP Produção"
                className="w-full rounded-lg bg-slate-950 border border-slate-700 px-2.5 py-1.5 text-slate-100"
              />
            </div>

            <div className="grid grid-cols-2 gap-2">
              <div>
                <label htmlFor={fId('env')} className="block text-[11px] text-slate-400 mb-1">
                  Ambiente
                </label>
                <select
                  id={fId('env')}
                  name="environment"
                  value={editing.environment}
                  onChange={(e) => setEditing({ ...editing, environment: e.target.value as Environment })}
                  className="w-full rounded-lg bg-slate-950 border border-slate-700 px-2.5 py-1.5 text-slate-100"
                >
                  <option value="DEV">DEV</option>
                  <option value="HML">HML</option>
                  <option value="PROD">PROD</option>
                </select>
              </div>
              <div>
                <label htmlFor={fId('port')} className="block text-[11px] text-slate-400 mb-1">
                  Porta
                </label>
                <input
                  id={fId('port')}
                  name="port"
                  type="number"
                  required
                  min={1}
                  max={65535}
                  value={editing.port}
                  onChange={(e) => setEditing({ ...editing, port: Number(e.target.value) })}
                  className="w-full rounded-lg bg-slate-950 border border-slate-700 px-2.5 py-1.5 text-slate-100"
                />
              </div>
            </div>

            <div>
              <label htmlFor={fId('host')} className="block text-[11px] text-slate-400 mb-1">
                Host / IP (VPN)
              </label>
              <input
                id={fId('host')}
                name="host"
                required
                autoComplete="off"
                value={editing.host}
                onChange={(e) => setEditing({ ...editing, host: e.target.value })}
                placeholder="10.0.0.15 ou 127.0.0.1"
                className="w-full rounded-lg bg-slate-950 border border-slate-700 px-2.5 py-1.5 text-slate-100 font-mono"
              />
            </div>

            <div className="grid grid-cols-2 gap-2">
              <div>
                <label htmlFor={fId('idType')} className="block text-[11px] text-slate-400 mb-1">
                  Identificador
                </label>
                <select
                  id={fId('idType')}
                  name="idType"
                  value={idType}
                  onChange={(e) => setIdType(e.target.value as 'serviceName' | 'sid')}
                  className="w-full rounded-lg bg-slate-950 border border-slate-700 px-2.5 py-1.5 text-slate-100"
                >
                  <option value="serviceName">Service Name</option>
                  <option value="sid">SID</option>
                </select>
              </div>
              <div>
                <label htmlFor={fId('idVal')} className="block text-[11px] text-slate-400 mb-1">
                  {idType === 'serviceName' ? 'Service Name' : 'SID'}
                </label>
                <input
                  id={fId('idVal')}
                  name="serviceOrSid"
                  required
                  autoComplete="off"
                  value={idType === 'serviceName' ? editing.serviceName ?? '' : editing.sid ?? ''}
                  onChange={(e) =>
                    setEditing(
                      idType === 'serviceName'
                        ? { ...editing, serviceName: e.target.value, sid: '' }
                        : { ...editing, sid: e.target.value, serviceName: '' },
                    )
                  }
                  placeholder="FREEPDB1"
                  className="w-full rounded-lg bg-slate-950 border border-slate-700 px-2.5 py-1.5 text-slate-100 font-mono"
                />
              </div>
            </div>

            <div className="grid grid-cols-2 gap-2">
              <div>
                <label htmlFor={fId('user')} className="block text-[11px] text-slate-400 mb-1">
                  Usuário
                </label>
                <input
                  id={fId('user')}
                  name="dbUsername"
                  required
                  autoComplete="off"
                  value={editing.username}
                  onChange={(e) => setEditing({ ...editing, username: e.target.value })}
                  className="w-full rounded-lg bg-slate-950 border border-slate-700 px-2.5 py-1.5 text-slate-100"
                />
              </div>
              <div>
                <label htmlFor={fId('pass')} className="block text-[11px] text-slate-400 mb-1">
                  Senha
                </label>
                <input
                  id={fId('pass')}
                  name="dbPassword"
                  type="password"
                  autoComplete="new-password"
                  value={editing.password}
                  onChange={(e) => setEditing({ ...editing, password: e.target.value })}
                  className="w-full rounded-lg bg-slate-950 border border-slate-700 px-2.5 py-1.5 text-slate-100"
                />
              </div>
            </div>

            <label htmlFor={fId('ssl')} className="flex items-center gap-2 text-slate-300 cursor-pointer pt-1">
              <input
                id={fId('ssl')}
                name="ssl"
                type="checkbox"
                checked={Boolean(editing.ssl)}
                onChange={(e) => setEditing({ ...editing, ssl: e.target.checked })}
                className="rounded accent-sky-500"
              />
              Usar SSL / TCPS (com verificação de certificado)
            </label>

            {formTestStatus && (
              <div role="status" className={statusBannerClass(formTestStatus)}>
                {formTestStatus.text}
              </div>
            )}

            <div className="flex items-center gap-2 pt-1">
              <button
                type="button"
                disabled={testingId === 'editing'}
                onClick={() =>
                  void runTest(
                    {
                      ...editing,
                      serviceName: idType === 'serviceName' ? editing.serviceName : undefined,
                      sid: idType === 'sid' ? editing.sid : undefined,
                    },
                    'form',
                  )
                }
                className="rounded-lg border border-slate-700 hover:bg-slate-800 px-3 py-2 font-medium text-slate-200 cursor-pointer"
              >
                {testingId === 'editing' ? 'Testando...' : 'Testar'}
              </button>
              <button
                type="submit"
                className="flex-1 rounded-lg bg-sky-700 hover:bg-sky-600 py-2 font-bold text-white cursor-pointer"
              >
                Salvar no Cofre
              </button>
            </div>
          </form>
        )}

        {section === 'scripts' && (
          <div className="space-y-2">
            {scripts.length === 0 ? (
              <p className="text-xs text-slate-500 text-center py-6">
                Nenhum script salvo ainda. Use o botão "Salvar" no editor.
              </p>
            ) : (
              scripts.map((sc) => (
                <div
                  key={sc.id}
                  className="rounded-xl border border-slate-800 bg-slate-950/70 hover:border-slate-700 p-2.5 space-y-1.5"
                >
                  <div className="flex items-center justify-between gap-2">
                    <button
                      type="button"
                      onClick={() => {
                        onSelectScript(sc);
                        onClose();
                      }}
                      className="text-left text-xs font-semibold text-sky-300 hover:text-sky-200 truncate cursor-pointer"
                    >
                      {sc.name}
                    </button>
                    <button
                      type="button"
                      onClick={() => onRequestDeleteScript(sc)}
                      className="text-slate-500 hover:text-rose-400 cursor-pointer"
                      title="Remover script"
                      aria-label={`Remover script ${sc.name}`}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                  <pre className="text-[11px] font-mono text-slate-400 truncate">{sc.sql}</pre>
                </div>
              ))
            )}
          </div>
        )}
      </div>

      {/* Vault Export / Import footer */}
      <div className="border-t border-slate-800 p-2.5 flex items-center gap-1.5 bg-slate-950/60">
        <button
          type="button"
          onClick={onExportVault}
          className="flex-1 inline-flex items-center justify-center gap-1.5 rounded-lg border border-slate-700 hover:bg-slate-800 py-1.5 text-[11px] font-medium text-slate-200 cursor-pointer"
          title="Exportar cofre criptografado (.vault)"
        >
          <Download className="h-3.5 w-3.5 text-sky-400" />
          Exportar .vault
        </button>
        <button
          type="button"
          onClick={() => vaultInputRef.current?.click()}
          className="flex-1 inline-flex items-center justify-center gap-1.5 rounded-lg border border-slate-700 hover:bg-slate-800 py-1.5 text-[11px] font-medium text-slate-200 cursor-pointer"
          title="Importar cofre criptografado (.vault)"
        >
          <Upload className="h-3.5 w-3.5 text-emerald-400" />
          Importar .vault
        </button>
        <input
          ref={vaultInputRef}
          type="file"
          aria-label="Importar arquivo .vault criptografado"
          accept=".vault,.json"
          onChange={(e) => {
            const f = e.target.files?.[0];
            if (f) onImportVaultFile(f);
            e.target.value = '';
          }}
          className="hidden"
        />
      </div>
    </div>
  );

  return (
    <>
      {/* Desktop static sidebar */}
      <aside className="hidden lg:block shrink-0 h-full">{content}</aside>

      {/* Mobile overlay drawer */}
      {open && (
        <div className="lg:hidden fixed inset-0 z-40 flex">
          <div className="relative z-10 h-full">{content}</div>
          <div className="flex-1 bg-black/60 backdrop-blur-xs" onClick={onClose} />
        </div>
      )}
    </>
  );
}
