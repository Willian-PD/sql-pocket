import { useEffect, useId, useState } from 'react';
import { AlertTriangle, X } from 'lucide-react';

export interface ActionDialogConfig {
  title: string;
  description?: string;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
  input?: {
    label: string;
    type: 'text' | 'password';
    placeholder?: string;
    initialValue?: string;
    required?: boolean;
  };
  onConfirm: (value: string) => void | Promise<void>;
}

interface Props {
  config: ActionDialogConfig | null;
  onClose: () => void;
}

export function ActionDialog({ config, onClose }: Props) {
  const [value, setValue] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const titleId = useId();
  const inputId = useId();

  useEffect(() => {
    setValue(config?.input?.initialValue ?? '');
    setSubmitting(false);
  }, [config]);

  useEffect(() => {
    if (!config) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === 'Escape' && !submitting) {
        onClose();
      }
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [config, submitting, onClose]);

  if (!config) return null;

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!config) return;
    if (config.input?.required !== false && config.input && !value.trim()) {
      return;
    }
    setSubmitting(true);
    try {
      await config.onConfirm(value);
      onClose();
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/75 backdrop-blur-xs"
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
    >
      <form
        onSubmit={(e) => void handleSubmit(e)}
        className={`w-full max-w-md rounded-2xl border bg-slate-900 shadow-2xl overflow-hidden ${
          config.danger ? 'border-rose-500/60' : 'border-slate-800'
        }`}
      >
        <div
          className={`flex items-center justify-between px-4 py-3 border-b ${
            config.danger
              ? 'bg-rose-950/70 border-rose-500/40 text-rose-200'
              : 'bg-slate-900 border-slate-800 text-slate-100'
          }`}
        >
          <div className="flex items-center gap-2">
            {config.danger && <AlertTriangle className="h-4 w-4 text-rose-400 shrink-0" />}
            <h2 id={titleId} className="text-sm font-bold">
              {config.title}
            </h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            disabled={submitting}
            className="text-slate-400 hover:text-white cursor-pointer"
            aria-label="Fechar diálogo"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="p-4 space-y-3 text-xs">
          {config.description && <p className="text-slate-300 leading-relaxed">{config.description}</p>}

          {config.input && (
            <div>
              <label htmlFor={inputId} className="block text-slate-300 font-medium mb-1.5">
                {config.input.label}
              </label>
              <input
                id={inputId}
                name={inputId}
                type={config.input.type}
                autoFocus
                autoComplete="off"
                required={config.input.required !== false}
                value={value}
                onChange={(e) => setValue(e.target.value)}
                placeholder={config.input.placeholder}
                className="w-full rounded-lg bg-slate-950 border border-slate-700 px-3 py-2 text-sm text-slate-100 placeholder:text-slate-500 focus:outline-none focus:border-sky-500"
              />
            </div>
          )}
        </div>

        <div className="flex items-center justify-end gap-2 bg-slate-950/70 border-t border-slate-800 px-4 py-3">
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="rounded-lg border border-slate-700 px-3 py-1.5 text-xs font-medium text-slate-300 hover:bg-slate-800 cursor-pointer"
          >
            {config.cancelLabel ?? 'Cancelar'}
          </button>
          <button
            type="submit"
            disabled={submitting}
            className={`rounded-lg px-4 py-1.5 text-xs font-bold text-white transition cursor-pointer disabled:opacity-40 ${
              config.danger ? 'bg-rose-700 hover:bg-rose-600' : 'bg-sky-700 hover:bg-sky-600'
            }`}
          >
            {submitting ? 'Processando...' : config.confirmLabel ?? 'Confirmar'}
          </button>
        </div>
      </form>
    </div>
  );
}
