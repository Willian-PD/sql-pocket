import type { VaultData } from '../../types/core';

export const VAULT_STORAGE_KEY = 'sqlpocket.vault.v1';
export const MIN_MASTER_PASSWORD_LENGTH = 8;
export const LEGACY_MIN_PASSWORD_LENGTH = 4;
export const MIN_PBKDF2_ITERATIONS = 100_000;
export const MAX_PBKDF2_ITERATIONS = 2_000_000;
const PBKDF2_ITERATIONS = 310_000;

export interface EncryptedVaultEnvelope {
  format: 'sqlpocket-vault';
  version: 1;
  kdf: 'PBKDF2-SHA256';
  iterations: number;
  salt: string; // base64 (16 bytes)
  iv: string; // base64 (12 bytes)
  ciphertext: string; // base64 (AES-256-GCM)
  updatedAt: string;
}

export interface EncryptVaultOptions {
  /** Allows re-encrypting an already-unlocked legacy vault created with a 4..7 char password. */
  allowLegacyLength?: boolean;
}

/**
 * Pluggable sync interface for future low-cost cloud storage
 * (Google Drive AppData, Cloudflare R2/KV, GitHub Private Gist, WebDAV).
 * Only encrypted EncryptedVaultEnvelope blobs ever cross this boundary.
 */
export interface VaultSyncProvider {
  readonly name: string;
  pull(): Promise<EncryptedVaultEnvelope | null>;
  push(envelope: EncryptedVaultEnvelope): Promise<void>;
}

export function createEmptyVault(includeDevSeed = Boolean(import.meta.env?.DEV)): VaultData {
  if (!includeDevSeed) {
    return {
      version: 1,
      connections: [],
      scripts: [],
    };
  }
  return {
    version: 1,
    connections: [
      {
        id: 'local-oracle-docker',
        name: 'Oracle Free 23 (Docker Local)',
        dialect: 'oracle',
        environment: 'DEV',
        host: '127.0.0.1',
        port: 1521,
        serviceName: 'FREEPDB1',
        username: 'app_user',
        password: 'AppPassword123',
        timeoutSec: 15,
      },
    ],
    scripts: [
      {
        id: 'script-pedidos-sample',
        name: 'Consultar pedidos (exemplo)',
        folder: 'Exemplos',
        dialect: 'oracle',
        sql: 'SELECT id, cliente, status, valor, criado_em\n  FROM pedidos\n ORDER BY id;',
        updatedAt: new Date().toISOString(),
      },
    ],
  };
}

function validateEnvelopeParams(envelope: EncryptedVaultEnvelope): {
  salt: Uint8Array;
  iv: Uint8Array;
  ciphertext: Uint8Array;
  iterations: number;
} {
  if (envelope?.format !== 'sqlpocket-vault' || envelope?.version !== 1) {
    throw new Error('Formato de arquivo .vault não suportado.');
  }
  if (envelope.kdf && envelope.kdf !== 'PBKDF2-SHA256') {
    throw new Error('KDF não suportado no arquivo .vault.');
  }
  const iterations = envelope.iterations;
  if (
    typeof iterations !== 'number' ||
    !Number.isInteger(iterations) ||
    iterations < MIN_PBKDF2_ITERATIONS ||
    iterations > MAX_PBKDF2_ITERATIONS
  ) {
    throw new Error(
      `Parâmetro iterations inválido no arquivo .vault (permitido: ${MIN_PBKDF2_ITERATIONS}..${MAX_PBKDF2_ITERATIONS}).`,
    );
  }
  if (
    typeof envelope.salt !== 'string' ||
    typeof envelope.iv !== 'string' ||
    typeof envelope.ciphertext !== 'string' ||
    !envelope.ciphertext
  ) {
    throw new Error('Arquivo .vault incompleto ou corrompido.');
  }
  let salt: Uint8Array;
  let iv: Uint8Array;
  let ciphertext: Uint8Array;
  try {
    salt = fromBase64(envelope.salt);
    iv = fromBase64(envelope.iv);
    ciphertext = fromBase64(envelope.ciphertext);
  } catch {
    throw new Error('Codificação base64 inválida no arquivo .vault.');
  }
  if (salt.length !== 16) {
    throw new Error('Tamanho de salt inválido no arquivo .vault (esperado 16 bytes).');
  }
  if (iv.length !== 12) {
    throw new Error('Tamanho de IV inválido no arquivo .vault (esperado 12 bytes).');
  }
  if (ciphertext.length < 16) {
    throw new Error('Ciphertext inválido no arquivo .vault.');
  }
  return { salt, iv, ciphertext, iterations };
}

async function deriveAesKey(masterPassword: string, salt: Uint8Array, iterations: number): Promise<CryptoKey> {
  const enc = new TextEncoder();
  const baseKey = await crypto.subtle.importKey(
    'raw',
    enc.encode(masterPassword),
    { name: 'PBKDF2' },
    false,
    ['deriveKey'],
  );
  return crypto.subtle.deriveKey(
    {
      name: 'PBKDF2',
      salt: salt as BufferSource,
      iterations,
      hash: 'SHA-256',
    },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  );
}

export async function encryptVault(
  data: VaultData,
  masterPassword: string,
  opts?: EncryptVaultOptions,
): Promise<EncryptedVaultEnvelope> {
  const minLen = opts?.allowLegacyLength ? LEGACY_MIN_PASSWORD_LENGTH : MIN_MASTER_PASSWORD_LENGTH;
  if (!masterPassword || masterPassword.length < minLen) {
    throw new Error(`A senha mestra precisa ter pelo menos ${minLen} caracteres.`);
  }
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const key = await deriveAesKey(masterPassword, salt, PBKDF2_ITERATIONS);

  const plaintext = new TextEncoder().encode(JSON.stringify(data));
  const cipherBuf = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv: iv as BufferSource },
    key,
    plaintext,
  );

  return {
    format: 'sqlpocket-vault',
    version: 1,
    kdf: 'PBKDF2-SHA256',
    iterations: PBKDF2_ITERATIONS,
    salt: toBase64(salt),
    iv: toBase64(iv),
    ciphertext: toBase64(new Uint8Array(cipherBuf)),
    updatedAt: new Date().toISOString(),
  };
}

export async function decryptVault(
  envelope: EncryptedVaultEnvelope,
  masterPassword: string,
): Promise<VaultData> {
  const { salt, iv, ciphertext, iterations } = validateEnvelopeParams(envelope);
  const key = await deriveAesKey(masterPassword, salt, iterations);
  try {
    const plainBuf = await crypto.subtle.decrypt(
      { name: 'AES-GCM', iv: iv as BufferSource },
      key,
      ciphertext as BufferSource,
    );
    const decoded = new TextDecoder().decode(plainBuf);
    const parsed = JSON.parse(decoded) as VaultData;
    if (!Array.isArray(parsed.connections) || !Array.isArray(parsed.scripts)) {
      throw new Error('Estrutura interna do cofre inválida.');
    }
    return parsed;
  } catch {
    throw new Error('Senha mestra incorreta ou arquivo .vault corrompido.');
  }
}

export function loadLocalEnvelope(): EncryptedVaultEnvelope | null {
  const raw = localStorage.getItem(VAULT_STORAGE_KEY);
  if (!raw) return null;
  try {
    return parseVaultFile(raw);
  } catch {
    return null;
  }
}

export function saveLocalEnvelope(envelope: EncryptedVaultEnvelope): void {
  localStorage.setItem(VAULT_STORAGE_KEY, JSON.stringify(envelope));
}

export function parseVaultFile(jsonText: string): EncryptedVaultEnvelope {
  let parsed: EncryptedVaultEnvelope;
  try {
    parsed = JSON.parse(jsonText) as EncryptedVaultEnvelope;
  } catch {
    throw new Error('Arquivo .vault não contém JSON válido.');
  }
  validateEnvelopeParams(parsed);
  return parsed;
}

function toBase64(bytes: Uint8Array): string {
  let binary = '';
  for (let i = 0; i < bytes.length; i++) {
    binary += String.fromCharCode(bytes[i]);
  }
  return btoa(binary);
}

function fromBase64(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}
