import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";
import type { FleetStreamEvent, PageInfo, ParsedApiError } from "@/lib/api/types";
import { createCoalescer } from "@/lib/hooks/coalescer";
import { createLatestRequest } from "@/lib/hooks/latest-request";
import {
  API_CHUNK_SIZE,
  DEFAULT_PAGE_SIZE,
  computePageWindow,
  sliceChunkForPage,
  type PageSizeOption,
} from "@/lib/views/pagination";

export type ChunkFetchOutcome<T, M> =
  | { ok: true; items: T[]; pagination: PageInfo; meta: M }
  | { ok: false; error: ParsedApiError };

export type ChunkFetcher<T, M> = (args: {
  limit: number;
  offset: number;
  signal: AbortSignal;
}) => Promise<ChunkFetchOutcome<T, M>>;

export interface ChunkedPaginationState<T, M> {
  items: T[];
  meta: M | null;
  pagination: PageInfo;
  page: number;
  pageSize: PageSizeOption;
  totalPages: number;
  rangeStart: number;
  rangeEnd: number;
  loaded: boolean;
  loading: boolean;
  loadingChunk: boolean;
  refreshing: boolean;
  error: ParsedApiError | null;
}

export interface ChunkedPaginationControllerOptions {
  initialPageSize?: PageSizeOption;
  chunkSize?: number;
  coalesceMs?: number;
  networkErrorMessage?: string;
}

export interface ChunkedPaginationController<T, M> {
  getState(): ChunkedPaginationState<T, M>;
  subscribe(listener: () => void): () => void;
  setFilter(filterKey: string, fetcher: ChunkFetcher<T, M>): void;
  setPage(page: number): void;
  setPageSize(pageSize: PageSizeOption): void;
  scheduleRefresh(): void;
  refresh(): void;
  dispose(): void;
}

const DEFAULT_COALESCE_MS = 250;

export function createChunkedPaginationController<T, M>(
  options: ChunkedPaginationControllerOptions = {},
): ChunkedPaginationController<T, M> {
  const chunkSize = options.chunkSize ?? API_CHUNK_SIZE;
  const coalesceMs = options.coalesceMs ?? DEFAULT_COALESCE_MS;
  const networkErrorMessage =
    options.networkErrorMessage ?? "Unable to reach the Hibernator API. Check your network connection and retry.";

  const latest = createLatestRequest();
  const listeners = new Set<() => void>();
  const chunks = new Map<number, T[]>();

  let currentFilterKey = "";
  let currentFetcher: ChunkFetcher<T, M> | null = null;
  let initialized = false;

  let page = 1;
  let pageSize: PageSizeOption = options.initialPageSize ?? DEFAULT_PAGE_SIZE;
  let meta: M | null = null;
  let pagination: PageInfo = { total: 0, limit: chunkSize, offset: 0, hasMore: false };
  let visibleItems: T[] = [];
  let loaded = false;
  let loading = true;
  let loadingChunk = false;
  let refreshing = false;
  let error: ParsedApiError | null = null;

  const buildSnapshot = (): ChunkedPaginationState<T, M> => {
    const win = computePageWindow(page, pageSize, pagination.total, chunkSize);
    return {
      items: visibleItems,
      meta,
      pagination,
      page: win.page,
      pageSize,
      totalPages: win.totalPages,
      rangeStart: win.rangeStart,
      rangeEnd: win.rangeEnd,
      loaded,
      loading,
      loadingChunk,
      refreshing,
      error,
    };
  };

  let snapshot: ChunkedPaginationState<T, M> = buildSnapshot();

  const emit = () => {
    snapshot = buildSnapshot();
    for (const listener of listeners) {
      listener();
    }
  };

  const loadChunk = (chunkIndex: number, mode: "initial" | "chunk" | "refresh") => {
    if (!currentFetcher) {
      return;
    }
    const fetcher = currentFetcher;
    const signal = latest.begin();
    const requestFilterKey = currentFilterKey;

    if (mode === "initial") {
      loading = true;
      loadingChunk = false;
      refreshing = false;
    } else if (mode === "chunk") {
      loading = false;
      loadingChunk = true;
      refreshing = false;
    } else {
      loading = false;
      loadingChunk = false;
      refreshing = true;
    }
    emit();

    const offset = chunkIndex * chunkSize;
    void (async () => {
      let outcome: ChunkFetchOutcome<T, M>;
      try {
        outcome = await fetcher({ limit: chunkSize, offset, signal });
      } catch {
        if (signal.aborted) {
          return;
        }
        outcome = {
          ok: false,
          error: {
            status: 0,
            code: "network_error",
            message: networkErrorMessage,
          },
        };
      }

      if (signal.aborted || requestFilterKey !== currentFilterKey) {
        return;
      }

      if (!outcome.ok) {
        error = outcome.error;
        loading = false;
        loadingChunk = false;
        refreshing = false;
        emit();
        return;
      }

      chunks.set(chunkIndex, outcome.items);
      meta = outcome.meta;
      pagination = outcome.pagination;
      loaded = true;
      error = null;

      const maxPage = Math.max(1, Math.ceil(pagination.total / pageSize));
      if (page > maxPage) {
        page = maxPage;
      }

      const win = computePageWindow(page, pageSize, pagination.total, chunkSize);
      if (win.chunkIndex !== chunkIndex && !chunks.has(win.chunkIndex)) {
        // Total shrank past the refreshed chunk so the clamped page lives in an earlier uncached chunk.
        loadChunk(win.chunkIndex, "chunk");
        return;
      }

      visibleItems = sliceChunkForPage(chunks.get(win.chunkIndex), win.page, pageSize, chunkSize);
      loading = false;
      loadingChunk = false;
      refreshing = false;
      emit();
    })();
  };

  const refreshActiveChunk = (isBackground: boolean) => {
    if (!currentFetcher) {
      return;
    }
    const win = computePageWindow(page, pageSize, pagination.total, chunkSize);
    for (const key of Array.from(chunks.keys())) {
      if (key !== win.chunkIndex) {
        chunks.delete(key);
      }
    }
    loadChunk(win.chunkIndex, isBackground ? "refresh" : "initial");
  };

  const coalescer = createCoalescer(() => {
    refreshActiveChunk(loaded);
  }, coalesceMs);

  return {
    getState() {
      return snapshot;
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    setFilter(filterKey: string, fetcher: ChunkFetcher<T, M>) {
      currentFetcher = fetcher;
      if (initialized && filterKey === currentFilterKey) {
        return;
      }
      const filterChanged = initialized && filterKey !== currentFilterKey;
      currentFilterKey = filterKey;
      initialized = true;
      coalescer.cancel();
      if (filterChanged) {
        chunks.clear();
        page = 1;
      }
      const win = computePageWindow(page, pageSize, pagination.total, chunkSize);
      if (!filterChanged && chunks.has(win.chunkIndex)) {
        visibleItems = sliceChunkForPage(chunks.get(win.chunkIndex), win.page, pageSize, chunkSize);
        loading = false;
        loadingChunk = false;
        refreshing = false;
        emit();
        return;
      }
      loadChunk(win.chunkIndex, loaded ? "chunk" : "initial");
    },
    setPage(nextPage: number) {
      const totalPages = Math.max(1, Math.ceil(pagination.total / pageSize));
      const clamped = Math.min(Math.max(1, Math.floor(nextPage)), totalPages);
      const win = computePageWindow(clamped, pageSize, pagination.total, chunkSize);
      if (clamped === page && chunks.has(win.chunkIndex) && !loadingChunk) {
        return;
      }
      page = clamped;
      if (chunks.has(win.chunkIndex)) {
        // Abort any in-flight fetch for a superseded chunk (e.g. user clicked 5 then back to 2).
        latest.cancel();
        visibleItems = sliceChunkForPage(chunks.get(win.chunkIndex), win.page, pageSize, chunkSize);
        loadingChunk = false;
        error = null;
        emit();
        return;
      }
      loadChunk(win.chunkIndex, "chunk");
    },
    setPageSize(nextSize: PageSizeOption) {
      if (nextSize === pageSize) {
        return;
      }
      pageSize = nextSize;
      page = 1;
      if (chunks.has(0)) {
        latest.cancel();
        visibleItems = sliceChunkForPage(chunks.get(0), 1, pageSize, chunkSize);
        loadingChunk = false;
        error = null;
        emit();
        return;
      }
      loadChunk(0, loaded ? "chunk" : "initial");
    },
    scheduleRefresh() {
      if (!initialized) {
        return;
      }
      coalescer.schedule();
    },
    refresh() {
      coalescer.cancel();
      refreshActiveChunk(loaded);
    },
    dispose() {
      coalescer.cancel();
      latest.cancel();
      initialized = false;
    },
  };
}

export interface UseChunkedPaginationOptions<T, M> extends ChunkedPaginationControllerOptions {
  filterKey: string;
  fetchChunk: ChunkFetcher<T, M>;
  refreshRevision: number;
}

export interface UseChunkedPaginationResult<T, M> extends ChunkedPaginationState<T, M> {
  setPage: (page: number) => void;
  setPageSize: (pageSize: PageSizeOption) => void;
  refresh: () => void;
}

export function useChunkedPagination<T, M>({
  filterKey,
  fetchChunk,
  refreshRevision,
  initialPageSize,
  chunkSize,
  coalesceMs,
  networkErrorMessage,
}: UseChunkedPaginationOptions<T, M>): UseChunkedPaginationResult<T, M> {
  const [controller] = useState(() =>
    createChunkedPaginationController<T, M>({
      initialPageSize,
      chunkSize,
      coalesceMs,
      networkErrorMessage,
    }),
  );

  const fetcherRef = useRef(fetchChunk);
  fetcherRef.current = fetchChunk;

  const state = useSyncExternalStore(
    controller.subscribe,
    controller.getState,
    controller.getState,
  );

  useEffect(() => {
    controller.setFilter(filterKey, (args) => fetcherRef.current(args));
  }, [controller, filterKey]);

  const seenRevisionRef = useRef(refreshRevision);
  useEffect(() => {
    if (refreshRevision === seenRevisionRef.current) {
      return;
    }
    seenRevisionRef.current = refreshRevision;
    controller.scheduleRefresh();
  }, [controller, refreshRevision]);

  useEffect(() => () => controller.dispose(), [controller]);

  const setPage = useCallback((nextPage: number) => controller.setPage(nextPage), [controller]);
  const setPageSize = useCallback((nextSize: PageSizeOption) => controller.setPageSize(nextSize), [controller]);
  const refresh = useCallback(() => controller.refresh(), [controller]);

  return {
    ...state,
    setPage,
    setPageSize,
    refresh,
  };
}

export function isReconnectFleetEvent(event: FleetStreamEvent): boolean {
  return !event.resourceKind && !event.namespace && !event.name;
}

export function matchesFleetEventPrefixes(
  event: FleetStreamEvent | null,
  prefixes: readonly string[],
): boolean {
  if (!event) {
    return false;
  }
  if (isReconnectFleetEvent(event)) {
    return true;
  }
  return prefixes.some((prefix) => event.type.startsWith(prefix));
}

export function useFilteredFleetRevision(
  revision: number,
  lastEvent: FleetStreamEvent | null,
  prefixes: readonly string[],
): number {
  const [filteredRevision, setFilteredRevision] = useState(0);
  const seenRevisionRef = useRef(revision);
  const prefixesRef = useRef(prefixes);
  prefixesRef.current = prefixes;

  useEffect(() => {
    if (revision === seenRevisionRef.current) {
      return;
    }
    seenRevisionRef.current = revision;
    if (matchesFleetEventPrefixes(lastEvent, prefixesRef.current)) {
      setFilteredRevision((prev) => prev + 1);
    }
  }, [revision, lastEvent]);

  return filteredRevision;
}
