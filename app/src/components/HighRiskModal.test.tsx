// @vitest-environment jsdom
import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { HighRiskModal } from './HighRiskModal';

describe('HighRiskModal (F2-MED-06)', () => {
  afterEach(() => {
    cleanup();
  });

  it('enforces checkbox, ARIA dialog semantics, Escape close, and resets ack on reopen', () => {
    const onCancel = vi.fn();
    const onConfirm = vi.fn();

    const pending1 = {
      sql: 'DELETE FROM pedidos;',
      kind: 'DML' as const,
      risk: 'HIGH' as const,
      warnings: ['DELETE sem cláusula WHERE'],
      connectionName: 'Oracle PROD',
    };

    const { rerender } = render(
      <HighRiskModal pending={pending1} onCancel={onCancel} onConfirm={onConfirm} />,
    );

    const dialog = screen.getByRole('dialog');
    expect(dialog).toHaveAttribute('aria-modal', 'true');

    const confirmBtn = screen.getByRole('button', { name: /Executar em PROD/i });
    expect(confirmBtn).toBeDisabled();

    const checkbox = screen.getByRole('checkbox');
    fireEvent.click(checkbox);
    expect(confirmBtn).toBeEnabled();

    // Closing via Escape calls onCancel
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onCancel).toHaveBeenCalledTimes(1);

    // Reopening with a new pending confirmation must reset checkbox to unchecked!
    rerender(<HighRiskModal pending={null} onCancel={onCancel} onConfirm={onConfirm} />);
    rerender(
      <HighRiskModal
        pending={{ ...pending1, sql: 'DROP TABLE pedidos;' }}
        onCancel={onCancel}
        onConfirm={onConfirm}
      />,
    );
    expect(screen.getByRole('checkbox')).not.toBeChecked();
    expect(screen.getByRole('button', { name: /Executar em PROD/i })).toBeDisabled();
  });
});
