import { useEffect, useMemo, useRef } from 'react';
import CodeMirror, { type ReactCodeMirrorRef } from '@uiw/react-codemirror';
import { PLSQL, sql } from '@codemirror/lang-sql';
import { oneDark } from '@codemirror/theme-one-dark';
import { EditorView, keymap } from '@codemirror/view';
import { FileSearch, Play, Save, Upload } from 'lucide-react';

interface Props {
  value: string;
  onChange: (val: string) => void;
  onExecute: () => void;
  onInspectEditor: () => void;
  onUploadFile: (file: File) => void;
  onSaveScript: () => void;
  canExecute: boolean;
  busy: boolean;
}

const MOBILE_SNIPPETS = ['SELECT ', 'FROM ', 'WHERE ', 'AND ', ';', '/', 'COMMIT;', 'ROLLBACK;'];

export function SqlEditor({
  value,
  onChange,
  onExecute,
  onInspectEditor,
  onUploadFile,
  onSaveScript,
  canExecute,
  busy,
}: Props) {
  const editorRef = useRef<ReactCodeMirrorRef>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // Keep latest handlers/flags in refs so CodeMirror extensions are memoized once (F2-MED-02).
  const stateRef = useRef({ onExecute, canExecute, busy });
  useEffect(() => {
    stateRef.current = { onExecute, canExecute, busy };
  }, [onExecute, canExecute, busy]);

  const extensions = useMemo(
    () => [
      sql({ dialect: PLSQL }),
      EditorView.contentAttributes.of({
        'aria-label': 'Editor de consultas SQL e PL/SQL',
      }),
      keymap.of([
        {
          key: 'Mod-Enter',
          run: () => {
            if (stateRef.current.canExecute && !stateRef.current.busy) {
              stateRef.current.onExecute();
            }
            return true;
          },
        },
      ]),
    ],
    [],
  );

  function insertSnippet(snippet: string) {
    const view = editorRef.current?.view;
    if (!view) {
      onChange(value + snippet);
      return;
    }
    const sel = view.state.selection.main;
    view.dispatch({
      changes: { from: sel.from, to: sel.to, insert: snippet },
      selection: { anchor: sel.from + snippet.length },
    });
    view.focus();
  }

  return (
    <section className="flex flex-col gap-2">
      {/* Action toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={onExecute}
            disabled={!canExecute || busy}
            className="inline-flex items-center gap-1.5 rounded-lg bg-sky-700 hover:bg-sky-600 disabled:opacity-40 px-3.5 py-2 text-xs font-bold text-white transition cursor-pointer"
            title="Executar comando atual (Ctrl+Enter)"
          >
            <Play className="h-3.5 w-3.5 fill-current" />
            {busy ? 'Executando...' : 'Executar'}
          </button>

          <button
            type="button"
            onClick={onInspectEditor}
            disabled={!value.trim() || busy}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 hover:bg-slate-800 disabled:opacity-40 px-3 py-2 text-xs font-medium text-slate-200 transition cursor-pointer"
            title="Analisar script (separar comandos e checar riscos)"
          >
            <FileSearch className="h-3.5 w-3.5 text-sky-400" />
            Inspecionar
          </button>
        </div>

        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => fileInputRef.current?.click()}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 hover:bg-slate-800 px-3 py-2 text-xs font-medium text-slate-200 transition cursor-pointer"
          >
            <Upload className="h-3.5 w-3.5 text-emerald-400" />
            Upload .sql / .txt
          </button>
          <input
            ref={fileInputRef}
            type="file"
            aria-label="Selecionar arquivo SQL ou TXT"
            accept=".sql,.txt,.pls,.pks,.pkb,.ddl,.dml,text/plain"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (f) onUploadFile(f);
              e.target.value = '';
            }}
            className="hidden"
          />

          <button
            type="button"
            onClick={onSaveScript}
            disabled={!value.trim()}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 hover:bg-slate-800 disabled:opacity-40 px-3 py-2 text-xs font-medium text-slate-200 transition cursor-pointer"
            title="Salvar script no cofre local"
          >
            <Save className="h-3.5 w-3.5 text-amber-400" />
            <span className="hidden sm:inline">Salvar</span>
          </button>
        </div>
      </div>

      {/* CodeMirror 6 SQL Editor */}
      <div className="rounded-xl border border-slate-800 overflow-hidden bg-[#282c34]">
        <CodeMirror
          ref={editorRef}
          value={value}
          height="210px"
          theme={oneDark}
          extensions={extensions}
          onChange={onChange}
          placeholder="Digite seu SQL / PL-SQL aqui ou suba um arquivo .sql / .txt (Ctrl+Enter para executar)..."
          basicSetup={{
            lineNumbers: true,
            highlightActiveLine: true,
            bracketMatching: true,
            autocompletion: true,
            foldGutter: false,
          }}
        />
      </div>

      {/* Quick touch snippet strip (handy on Android keyboards) */}
      <div className="flex items-center gap-1.5 overflow-x-auto pb-1">
        {MOBILE_SNIPPETS.map((s) => (
          <button
            key={s}
            type="button"
            onClick={() => insertSnippet(s)}
            className="shrink-0 rounded-md border border-slate-800 bg-slate-900 hover:bg-slate-800 px-2.5 py-1 text-[11px] font-mono text-slate-300 cursor-pointer"
          >
            {s.trim()}
          </button>
        ))}
      </div>
    </section>
  );
}
