import { describe, expect, it } from 'vitest';
import {
  createEmptyVault,
  decryptVault,
  encryptVault,
  parseVaultFile,
} from './crypto';

describe('Local E2EE Vault (AES-256-GCM)', () => {
  it('encrypts and decrypts connections and scripts round-trip without leaking plaintext', async () => {
    const vault = createEmptyVault(true);
    const envelope = await encryptVault(vault, 'MasterPass!2026');

    const serialized = JSON.stringify(envelope);
    expect(serialized).not.toContain('AppPassword123');
    expect(serialized).not.toContain('FREEPDB1');

    const parsed = parseVaultFile(serialized);
    const decrypted = await decryptVault(parsed, 'MasterPass!2026');
    expect(decrypted.connections).toHaveLength(1);
    expect(decrypted.connections[0].password).toBe('AppPassword123');
    expect(decrypted.scripts).toHaveLength(1);
  });

  it('produces an empty vault with no hardcoded credentials when includeDevSeed=false', () => {
    const prodVault = createEmptyVault(false);
    expect(prodVault.connections).toHaveLength(0);
    expect(prodVault.scripts).toHaveLength(0);
  });

  it('enforces >= 8 char minimum on new vaults while permitting legacy re-encryption when opted in', async () => {
    const vault = createEmptyVault(false);
    await expect(encryptVault(vault, '1234')).rejects.toThrow(/8 caracteres/i);
    const legacy = await encryptVault(vault, '1234', { allowLegacyLength: true });
    const out = await decryptVault(legacy, '1234');
    expect(out.version).toBe(1);
  });

  it('rejects wrong master password and tampered iterations / salt / iv', async () => {
    const vault = createEmptyVault(true);
    const envelope = await encryptVault(vault, 'CorrectPass#2026');

    await expect(decryptVault(envelope, 'WrongPass#2026')).rejects.toThrow(/incorreta/i);

    // Tampered low iterations (downgrade attack)
    expect(() => parseVaultFile(JSON.stringify({ ...envelope, iterations: 1 }))).toThrow(
      /iterations/i,
    );
    // Tampered huge iterations (CPU DoS)
    expect(() => parseVaultFile(JSON.stringify({ ...envelope, iterations: 999_999_999 }))).toThrow(
      /iterations/i,
    );
    // Invalid salt length
    expect(() => parseVaultFile(JSON.stringify({ ...envelope, salt: btoa('short') }))).toThrow(
      /salt/i,
    );
    // Invalid iv length
    expect(() => parseVaultFile(JSON.stringify({ ...envelope, iv: btoa('short') }))).toThrow(/IV/i);
  });
});
