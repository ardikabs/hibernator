"use client";

import { useId } from "react";
import {
  PAGE_SIZE_OPTIONS,
  buildPageNumbers,
  computePageWindow,
  type PageSizeOption,
} from "@/lib/views/pagination";

export interface PaginationBarProps {
  page: number;
  pageSize: PageSizeOption;
  total: number;
  unfilteredTotal?: number;
  loading?: boolean;
  onPageChange: (page: number) => void;
  onPageSizeChange: (pageSize: PageSizeOption) => void;
}

export function PaginationBar({
  page,
  pageSize,
  total,
  unfilteredTotal,
  loading = false,
  onPageChange,
  onPageSizeChange,
}: PaginationBarProps) {
  const selectId = useId();
  const win = computePageWindow(page, pageSize, total);
  const tokens = buildPageNumbers(win.page, win.totalPages);
  const showUnfiltered =
    typeof unfilteredTotal === "number" && unfilteredTotal > total;

  return (
    <div className="pagination-bar">
      <div className="pagination-bar__summary">
        <span className="muted tabular-nums">
          {win.total === 0
            ? "Showing 0 of 0"
            : `Showing ${win.rangeStart}–${win.rangeEnd} of ${win.total}`}
          {showUnfiltered ? ` (${unfilteredTotal} total)` : ""}
        </span>
        {loading ? (
          <span className="pagination-bar__loading muted" role="status" aria-live="polite">
            Loading page...
          </span>
        ) : null}
      </div>

      <div className="pagination-bar__controls">
        <label className="pagination-bar__size" htmlFor={selectId}>
          <span className="muted">Rows per page</span>
          <select
            id={selectId}
            className="select select--sm"
            value={pageSize}
            disabled={loading}
            onChange={(event) => onPageSizeChange(Number(event.target.value) as PageSizeOption)}
          >
            {PAGE_SIZE_OPTIONS.map((option) => (
              <option key={option} value={option}>
                {option}
              </option>
            ))}
          </select>
        </label>

        <nav className="pagination-bar__nav" aria-label="Pagination">
          <button
            type="button"
            className="btn btn--sm"
            disabled={win.page <= 1 || loading}
            onClick={() => onPageChange(win.page - 1)}
          >
            Previous
          </button>

          {tokens.map((token, idx) =>
            token === "ellipsis" ? (
              <span
                key={`ellipsis-${idx}`}
                className="pagination-bar__ellipsis muted"
                aria-hidden="true"
              >
                …
              </span>
            ) : (
              <button
                key={token}
                type="button"
                className={`btn btn--sm pagination-bar__page${token === win.page ? " btn--active" : ""}`}
                aria-current={token === win.page ? "page" : undefined}
                aria-label={`Page ${token}`}
                disabled={loading}
                onClick={() => onPageChange(token)}
              >
                {token}
              </button>
            ),
          )}

          <button
            type="button"
            className="btn btn--sm"
            disabled={win.page >= win.totalPages || loading}
            onClick={() => onPageChange(win.page + 1)}
          >
            Next
          </button>
        </nav>
      </div>
    </div>
  );
}
