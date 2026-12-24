import {
  BridgeApiError,
  type ConnectionConfig,
  type ExecuteOptions,
  type ExecutionResponse,
  type InspectionReport,
  type SessionInfo,
} from '../types/core';

/**
 * Transport-agnostic bridge to core-go.
 * Phase 2 uses HttpBridge (127.0.0.1 local daemon).
 * Phase 3 swaps this single implementation for Tauri invoke() (Desktop + Android .aar)
 * with zero changes in React components.
 */
export interface SQLPocketBridge {
  health(): Promise<{ status: string; dialects: string[] }>;
  testConnection(cfg: ConnectionConfig): Promise<{ ok: boolean; latencyMs: number }>;
  openSession(cfg: ConnectionConfig): Promise<SessionInfo>;
  listSessions(): Promise<SessionInfo[]>;
  pingSession(sessionId: string): Promise<void>;
  closeSession(sessionId: string): Promise<void>;
  inspectFile(bytes: Uint8Array, filename: string): Promise<InspectionReport>;
  inspectText(text: string, filename?: string): Promise<InspectionReport>;
  execute(sessionId: string, sql: string, opts?: ExecuteOptions): Promise<ExecutionResponse>;
  commit(sessionId: string): Promise<void>;
  rollback(sessionId: string): Promise<void>;
  cancel(sessionId: string): Promise<void>;
}

const TOKEN_STORAGE_KEY = 'sqlpocket.bridge.token';
const BASE_URL_STORAGE_KEY = 'sqlpocket.bridge.baseUrl';

export function getSavedBridgeConfig(): { baseUrl: string; token: string } {
  const envToken = (import.meta.env.VITE_SQLPOCKET_TOKEN as string | undefined) ?? '';
  const envBaseUrl = (import.meta.env.VITE_SQLPOCKET_URL as string | undefined) ?? '';
  // Migrate away from legacy localStorage token persistence (F2-BAIXA-01).
  if (typeof localStorage !== 'undefined') {
    localStorage.removeItem(TOKEN_STORAGE_KEY);
  }
  const sessionToken =
    typeof sessionStorage !== 'undefined' ? sessionStorage.getItem(TOKEN_STORAGE_KEY) : null;
  const savedBaseUrl =
    typeof localStorage !== 'undefined' ? localStorage.getItem(BASE_URL_STORAGE_KEY) : null;
  return {
    baseUrl: savedBaseUrl ?? envBaseUrl,
    token: sessionToken ?? envToken,
  };
}

export function saveBridgeConfig(baseUrl: string, token: string): void {
  if (typeof localStorage !== 'undefined') {
    localStorage.setItem(BASE_URL_STORAGE_KEY, baseUrl.trim());
    localStorage.removeItem(TOKEN_STORAGE_KEY);
  }
  if (typeof sessionStorage !== 'undefined') {
    if (token.trim()) {
      sessionStorage.setItem(TOKEN_STORAGE_KEY, token.trim());
    } else {
      sessionStorage.removeItem(TOKEN_STORAGE_KEY);
    }
  }
}

export class HttpBridge implements SQLPocketBridge {
  private baseUrl: string;
  private token: string;

  constructor(baseUrl = '', token = '') {
    this.baseUrl = baseUrl.replace(/\/+$/, '');
    this.token = token;
  }

  configure(baseUrl: string, token: string): void {
    this.baseUrl = baseUrl.replace(/\/+$/, '');
    this.token = token.trim();
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = {};
    if (this.token) {
      headers['X-SQLPocket-Token'] = this.token;
    }
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }

    const res = await fetch(`${this.baseUrl}${path}`, {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });

    const text = await res.text();
    let parsed: Record<string, unknown> = {};
    if (text) {
      try {
        parsed = JSON.parse(text) as Record<string, unknown>;
      } catch {
        parsed = { message: text };
      }
    }

    if (!res.ok) {
      throw new BridgeApiError(
        res.status,
        String(parsed.code ?? 'HTTP_ERROR'),
        String(parsed.message ?? `HTTP ${res.status}`),
        parsed.details as BridgeApiError['details'],
      );
    }
    return parsed as T;
  }

  health(): Promise<{ status: string; dialects: string[] }> {
    return this.request('GET', '/api/health');
  }

  testConnection(cfg: ConnectionConfig): Promise<{ ok: boolean; latencyMs: number }> {
    return this.request('POST', '/api/connections/test', cfg);
  }

  openSession(cfg: ConnectionConfig): Promise<SessionInfo> {
    return this.request('POST', '/api/sessions', cfg);
  }

  async listSessions(): Promise<SessionInfo[]> {
    const data = await this.request<{ sessions: SessionInfo[] }>('GET', '/api/sessions');
    return data.sessions ?? [];
  }

  async pingSession(sessionId: string): Promise<void> {
    await this.request('POST', `/api/sessions/${encodeURIComponent(sessionId)}/ping`);
  }

  async closeSession(sessionId: string): Promise<void> {
    await this.request('DELETE', `/api/sessions/${encodeURIComponent(sessionId)}`);
  }

  inspectFile(bytes: Uint8Array, filename: string): Promise<InspectionReport> {
    return this.request('POST', '/api/files/inspect', {
      filename,
      contentBase64: bytesToBase64(bytes),
    });
  }

  inspectText(text: string, filename = 'inline.sql'): Promise<InspectionReport> {
    return this.request('POST', '/api/files/inspect', { filename, text });
  }

  execute(sessionId: string, sql: string, opts?: ExecuteOptions): Promise<ExecutionResponse> {
    return this.request('POST', `/api/sessions/${encodeURIComponent(sessionId)}/execute`, {
      sql,
      page: opts?.page ?? 1,
      pageSize: opts?.pageSize ?? 50,
      allowHighRisk: opts?.allowHighRisk ?? false,
    });
  }

  async commit(sessionId: string): Promise<void> {
    await this.request('POST', `/api/sessions/${encodeURIComponent(sessionId)}/commit`);
  }

  async rollback(sessionId: string): Promise<void> {
    await this.request('POST', `/api/sessions/${encodeURIComponent(sessionId)}/rollback`);
  }

  async cancel(sessionId: string): Promise<void> {
    await this.request('POST', `/api/sessions/${encodeURIComponent(sessionId)}/cancel`);
  }
}

export function bytesToBase64(bytes: Uint8Array): string {
  const chunkSize = 0x8000;
  const parts: string[] = [];
  for (let i = 0; i < bytes.length; i += chunkSize) {
    parts.push(String.fromCharCode(...bytes.subarray(i, i + chunkSize)));
  }
  return btoa(parts.join(''));
}

const saved = getSavedBridgeConfig();
export const bridge = new HttpBridge(saved.baseUrl, saved.token);
