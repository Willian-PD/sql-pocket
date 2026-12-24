// @vitest-environment jsdom
import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  createEmptyVault,
  encryptVault,
  loadLocalEnvelope,
  saveLocalEnvelope,
} from '../features/vault/crypto';
import { VaultLockScreen } from './VaultLockScreen';

describe('VaultLockScreen (F2-CRIT-02)', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  afterEach(() => {
    cleanup();
  });

  it('does NOT overwrite existing localStorage vault when importing a .vault with wrong password', async () => {
    const existingVault = createEmptyVault(true);
    const existingEnv = await encryptVault(existingVault, 'ExistingPass!2026');
    saveLocalEnvelope(existingEnv);

    const otherVault = createEmptyVault(false);
    const otherEnv = await encryptVault(otherVault, 'OtherFilePass!2026');
    const serializedOther = JSON.stringify(otherEnv);

    const onUnlocked = vi.fn();
    const { container } = render(<VaultLockScreen onUnlocked={onUnlocked} />);

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
    const file = new File([serializedOther], 'backup.vault', { type: 'application/json' });
    // Polyfill File.prototype.text in jsdom if absent
    Object.defineProperty(file, 'text', { value: () => Promise.resolve(serializedOther) });
    fireEvent.change(fileInput, { target: { files: [file] } });

    await waitFor(() => {
      expect(screen.getByText(/Importação pendente/i)).toBeInTheDocument();
    });

    // Existing localStorage MUST remain untouched BEFORE password validation!
    expect(loadLocalEnvelope()?.ciphertext).toBe(existingEnv.ciphertext);

    // Submitting wrong password fails AND still preserves existing localStorage!
    fireEvent.change(screen.getByLabelText(/Senha Mestra do Arquivo/i), {
      target: { value: 'WrongPassword123' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Validar e Aplicar/i }));

    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent(/incorreta/i);
    });
    expect(loadLocalEnvelope()?.ciphertext).toBe(existingEnv.ciphertext);
    expect(onUnlocked).not.toHaveBeenCalled();
  });

  it('asks for explicit modal confirmation before resetting an existing vault', async () => {
    const existingEnv = await encryptVault(createEmptyVault(true), 'ExistingPass!2026');
    saveLocalEnvelope(existingEnv);

    render(<VaultLockScreen onUnlocked={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: /Resetar cofre/i }));

    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(screen.getByText(/Resetar Cofre Local/i)).toBeInTheDocument();
  });
});
