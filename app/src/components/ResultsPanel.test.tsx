// @vitest-environment jsdom
import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ResultsPanel } from './ResultsPanel';

describe('ResultsPanel (F2-ALTA-03 & F2-MED-01)', () => {
  afterEach(() => {
    cleanup();
  });

  it('renders duplicate column names without React duplicate key warnings', () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    render(
      <ResultsPanel
        result={{
          columns: [
            { name: 'ID', type: 'NUMBER' },
            { name: 'ID', type: 'NUMBER' },
          ],
          rows: [[1, 2]],
          rowsAffected: 0,
          hasMore: false,
          page: 1,
          pageSize: 50,
          elapsedMs: 3,
          isResultSet: true,
        }}
        error={null}
        history={[]}
        busy={false}
        onPageChange={vi.fn()}
        onLoadHistorySql={vi.fn()}
      />,
    );

    expect(screen.getAllByText('ID')).toHaveLength(2);
    expect(errSpy).not.toHaveBeenCalled();
    errSpy.mockRestore();
  });

  it('shows execution error visibly even when operator was on DBMS_OUTPUT tab and hides stale green output', () => {
    const { rerender } = render(
      <ResultsPanel
        result={{
          rowsAffected: 1,
          hasMore: false,
          page: 1,
          pageSize: 50,
          elapsedMs: 9,
          dbmsOutput: 'Ola SQL Pocket',
          message: '1 row(s) affected.',
          isResultSet: false,
        }}
        error={null}
        history={[]}
        busy={false}
        onPageChange={vi.fn()}
        onLoadHistorySql={vi.fn()}
      />,
    );

    // Operator switches to DBMS_OUTPUT tab
    fireEvent.click(screen.getByRole('tab', { name: /DBMS_OUTPUT/i }));
    expect(screen.getByText('Ola SQL Pocket')).toBeInTheDocument();

    // Next execution fails -> result is cleared (null) and error is set
    rerender(
      <ResultsPanel
        result={null}
        error="[EXECUTION_ERROR] ORA-00942: table or view does not exist"
        history={[]}
        busy={false}
        onPageChange={vi.fn()}
        onLoadHistorySql={vi.fn()}
      />,
    );

    expect(screen.getByRole('alert')).toHaveTextContent(/ORA-00942/);
    expect(screen.queryByText('1 row(s) affected.')).not.toBeInTheDocument();
    expect(screen.queryByText('Ola SQL Pocket')).not.toBeInTheDocument();
  });
});
