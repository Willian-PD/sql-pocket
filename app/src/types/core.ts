export type Dialect = 'oracle' | 'postgres' | 'mysql' | 'mssql';

export type Environment = 'DEV' | 'HML' | 'PROD';

export interface ConnectionConfig {
  id: string;
  name: string;
  dialect: Dialect;
  environment: Environment;
  host: string;
  port: number;
  serviceName?: string;
  sid?: string;
  database?: string;
  username: string;
  password: string;
  ssl?: boolean;
  timeoutSec?: number;
  options?: Record<string, string>;
}

export interface SavedScript {
  id: string;
  name: string;
  folder?: string;
  dialect: Dialect;
  sql: string;
  updatedAt: string;
}

export interface VaultData {
  version: number;
  connections: ConnectionConfig[];
  scripts: SavedScript[];
}

export interface SessionInfo {
  sessionId: string;
  connectionId: string;
  connectionName: string;
  dialect: Dialect;
  environment: Environment;
  hasUncommittedChanges: boolean;
  pendingDmlCount: number;
  busy: boolean;
  createdAt: string;
  lastActivity: string;
}

export type StatementKind =
  | 'READ'
  | 'DML'
  | 'DDL'
  | 'PLSQL'
  | 'TCL'
  | 'SESSION'
  | 'SQLPLUS_EXEC'
  | 'UNKNOWN';

export type RiskLevel = 'LOW' | 'MEDIUM' | 'HIGH';

export interface InspectedStatement {
  index: number;
  sql: string;
  startLine: number;
  endLine: number;
  isPlsql: boolean;
  kind: StatementKind;
  tclAction?: string;
  risk: RiskLevel;
  executable: boolean;
  hasForUpdate?: boolean;
  warnings?: string[];
}

export interface InspectionReport {
  filename: string;
  extension: string;
  encoding: string;
  isBinary: boolean;
  isSql: boolean;
  confidence: number;
  reason?: string;
  highestRisk: RiskLevel;
  statements: InspectedStatement[];
  skippedDirectives?: string[];
}

export interface ColumnMeta {
  name: string;
  type: string;
}

export interface QueryResult {
  columns?: ColumnMeta[];
  rows?: unknown[][];
  rowsAffected: number;
  hasMore: boolean;
  page: number;
  pageSize: number;
  elapsedMs: number;
  dbmsOutput?: string;
  dbmsOutputTruncated?: boolean;
  message?: string;
  isResultSet: boolean;
  txReset?: boolean;
}

export interface ExecutionResponse {
  result: QueryResult;
  hasUncommittedChanges: boolean;
  pendingDmlCount: number;
}

export interface ExecuteOptions {
  page?: number;
  pageSize?: number;
  allowHighRisk?: boolean;
}

export interface HistoryEntry {
  id: string;
  timestamp: string;
  connectionName: string;
  environment: Environment;
  sql: string;
  status: 'OK' | 'ERROR' | 'BLOCKED';
  elapsedMs?: number;
  rowsAffected?: number;
  message?: string;
}

export class BridgeApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details?: {
    kind?: StatementKind;
    risk?: RiskLevel;
    warnings?: string[];
  };

  constructor(
    status: number,
    code: string,
    message: string,
    details?: { kind?: StatementKind; risk?: RiskLevel; warnings?: string[] },
  ) {
    super(message);
    this.name = 'BridgeApiError';
    this.status = status;
    this.code = code;
    this.details = details;
  }
}
