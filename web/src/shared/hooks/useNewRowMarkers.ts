import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

// Only mark rows added to an existing page, not the first result after a filter change.
export function useNewRowMarkers({ dataVersion, enabled, paused, resetKey, rows }: {
  dataVersion?: number;
  enabled: boolean;
  paused: boolean;
  resetKey?: string;
  rows: readonly { id: string | number }[];
}) {
  const rowIds = useMemo(() => rows.map((row) => String(row.id)), [rows]);
  const previousRowIdsRef = useRef<Set<string> | null>(null);
  const previousResetKeyRef = useRef<string | undefined>(undefined);
  const [markedRowIds, setMarkedRowIds] = useState<Set<string>>(() => new Set());

  const clearMarkedRowId = useCallback((rowId: string) => {
    setMarkedRowIds((current) => {
      if (!current.has(rowId)) return current;
      const next = new Set(current);
      next.delete(rowId);
      return next;
    });
  }, []);

  useEffect(() => {
    const clearActiveBatch = () => {
      setMarkedRowIds((current) => (current.size === 0 ? current : new Set()));
    };
    if (paused) {
      clearActiveBatch();
      return;
    }
    const previousIds = previousRowIdsRef.current;
    const resetChanged = previousResetKeyRef.current !== resetKey;
    previousResetKeyRef.current = resetKey;
    previousRowIdsRef.current = new Set(rowIds);
    if (resetChanged || !enabled || !rowIds.length || !previousIds) {
      clearActiveBatch();
      return;
    }
    const addedIds = rowIds.filter((id) => !previousIds.has(id));
    if (addedIds.length) setMarkedRowIds(new Set(addedIds));
  }, [dataVersion, enabled, paused, resetKey, rowIds]);

  return { clearMarkedRowId, markedRowIds };
}
