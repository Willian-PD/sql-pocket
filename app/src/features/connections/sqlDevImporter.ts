import type { ConnectionConfig, Environment } from '../../types/core';

export interface ImportSummary {
  connections: ConnectionConfig[];
  warnings: string[];
}

function inferEnvironment(name: string, host: string): Environment {
  const combined = `${name} ${host}`.toUpperCase();
  if (/(^|[^A-Z0-9])(PROD|PRD|PRODUCAO|PRODUÇÃO)([^A-Z0-9]|$)/.test(combined)) return 'PROD';
  if (/(^|[^A-Z0-9])(HML|HOMOL|HOMOLOG|STG|STAGING|QA)([^A-Z0-9]|$)/.test(combined)) return 'HML';
  return 'DEV';
}

function makeId(prefix: string, idx: number): string {
  return `${prefix}-${Date.now()}-${idx}-${Math.random().toString(36).slice(2, 7)}`;
}

/**
 * Imports Oracle connections from either:
 * 1) Oracle SQL Developer `connections.json` (19c+ / VS Code extension export)
 * 2) Oracle `tnsnames.ora`
 */
export function importOracleConnections(rawText: string, filename = ''): ImportSummary {
  const trimmed = rawText.trim();
  if (!trimmed) {
    return { connections: [], warnings: ['Arquivo vazio.'] };
  }

  if (trimmed.startsWith('{') || trimmed.startsWith('[') || filename.toLowerCase().endsWith('.json')) {
    return importSqlDeveloperJson(trimmed);
  }
  return importTnsNamesOra(trimmed);
}

interface SqlDevConnInfo {
  hostname?: string;
  host?: string;
  port?: string | number;
  serviceName?: string;
  sid?: string;
  user?: string;
  username?: string;
  customUrl?: string;
}

interface SqlDevEntry {
  name?: string;
  info?: SqlDevConnInfo;
  hostname?: string;
  port?: string | number;
  serviceName?: string;
  sid?: string;
  user?: string;
}

function importSqlDeveloperJson(jsonText: string): ImportSummary {
  const warnings: string[] = [];
  const connections: ConnectionConfig[] = [];

  let parsed: unknown;
  try {
    parsed = JSON.parse(jsonText);
  } catch {
    return { connections: [], warnings: ['JSON inválido ao importar connections.json.'] };
  }

  const list: SqlDevEntry[] = Array.isArray(parsed)
    ? (parsed as SqlDevEntry[])
    : Array.isArray((parsed as { connections?: SqlDevEntry[] })?.connections)
      ? (parsed as { connections: SqlDevEntry[] }).connections
      : [];

  if (list.length === 0) {
    return { connections: [], warnings: ['Nenhuma conexão encontrada no JSON do SQL Developer.'] };
  }

  list.forEach((entry, idx) => {
    const info = entry.info ?? entry;
    const name = (entry.name || `Oracle ${idx + 1}`).trim();
    const host = (info.hostname || (info as SqlDevConnInfo).host || '').trim();
    const portNum = Number(info.port) || 1521;
    const serviceName = (info.serviceName || '').trim();
    const sid = !serviceName ? (info.sid || '').trim() : '';
    const username = (info.user || (info as SqlDevConnInfo).username || '').trim();

    if (!host || (!serviceName && !sid)) {
      warnings.push(`Conexão "${name}" ignorada: host ou serviceName/SID ausente.`);
      return;
    }

    connections.push({
      id: makeId('sqldev', idx),
      name,
      dialect: 'oracle',
      environment: inferEnvironment(name, host),
      host,
      port: portNum,
      serviceName: serviceName || undefined,
      sid: sid || undefined,
      username,
      password: '', // SQL Developer exports encrypted/omitted passwords; user fills once in vault.
      timeoutSec: 15,
    });
  });

  if (connections.length > 0) {
    warnings.push('Senhas não são importadas do SQL Developer — preencha a senha de cada conexão ao conectar.');
  }

  return { connections, warnings };
}

function importTnsNamesOra(rawText: string): ImportSummary {
  const warnings: string[] = [];
  const connections: ConnectionConfig[] = [];

  // Strip '#' comments
  const cleaned = rawText
    .split(/\r?\n/)
    .map((line) => line.replace(/#.*$/, ''))
    .join('\n');

  // Parse top-level ALIAS = (DESCRIPTION = (...)) blocks by tracking parentheses balance.
  const entryStartRe = /(^|\n)\s*([A-Za-z0-9_.\-,]+)\s*=\s*\(/g;
  let match: RegExpExecArray | null;
  let idx = 0;

  while ((match = entryStartRe.exec(cleaned)) !== null) {
    const aliasRaw = match[2].split(',')[0].trim();
    const openParenIdx = entryStartRe.lastIndex - 1;
    let depth = 1;
    let pos = openParenIdx + 1;
    while (pos < cleaned.length && depth > 0) {
      if (cleaned[pos] === '(') depth++;
      else if (cleaned[pos] === ')') depth--;
      pos++;
    }
    const block = cleaned.slice(openParenIdx, pos);
    entryStartRe.lastIndex = pos;

    const hostMatch = /\(\s*HOST\s*=\s*([^)\s]+)\s*\)/i.exec(block);
    const portMatch = /\(\s*PORT\s*=\s*(\d+)\s*\)/i.exec(block);
    const svcMatch = /\(\s*SERVICE_NAME\s*=\s*([^)\s]+)\s*\)/i.exec(block);
    const sidMatch = /\(\s*SID\s*=\s*([^)\s]+)\s*\)/i.exec(block);
    const protoMatch = /\(\s*PROTOCOL\s*=\s*([^)\s]+)\s*\)/i.exec(block);

    const host = hostMatch?.[1]?.trim() ?? '';
    const serviceName = svcMatch?.[1]?.trim() ?? '';
    const sid = !serviceName ? (sidMatch?.[1]?.trim() ?? '') : '';

    if (!host || (!serviceName && !sid)) {
      warnings.push(`Entrada TNS "${aliasRaw}" ignorada (sem HOST ou SERVICE_NAME/SID).`);
      continue;
    }

    connections.push({
      id: makeId('tns', idx++),
      name: aliasRaw,
      dialect: 'oracle',
      environment: inferEnvironment(aliasRaw, host),
      host,
      port: portMatch ? Number(portMatch[1]) : 1521,
      serviceName: serviceName || undefined,
      sid: sid || undefined,
      username: '',
      password: '',
      ssl: protoMatch?.[1]?.toUpperCase() === 'TCPS',
      timeoutSec: 15,
    });
  }

  if (connections.length === 0) {
    warnings.push('Nenhuma entrada válida encontrada no tnsnames.ora.');
  } else {
    warnings.push('Entradas TNS importadas — preencha usuário e senha antes de conectar.');
  }

  return { connections, warnings };
}
