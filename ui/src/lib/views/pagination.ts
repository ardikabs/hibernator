export const API_CHUNK_SIZE = 100;

export const PAGE_SIZE_OPTIONS = [25, 50, 100] as const;

export type PageSizeOption = (typeof PAGE_SIZE_OPTIONS)[number];

export const DEFAULT_PAGE_SIZE: PageSizeOption = 25;

export interface PageWindow {
  page: number;
  pageSize: number;
  total: number;
  totalPages: number;
  globalStart: number;
  globalEnd: number;
  rangeStart: number;
  rangeEnd: number;
  chunkIndex: number;
  chunkOffset: number;
  localStart: number;
  localEnd: number;
}

export function computePageWindow(
  page: number,
  pageSize: number,
  total: number,
  chunkSize: number = API_CHUNK_SIZE,
): PageWindow {
  const safeTotal = Math.max(0, Math.floor(total));
  const safePageSize = Math.max(1, Math.floor(pageSize));
  const safeChunkSize = Math.max(1, Math.floor(chunkSize));
  const totalPages = Math.max(1, Math.ceil(safeTotal / safePageSize));
  const safePage = Math.min(Math.max(1, Math.floor(page)), totalPages);

  const globalStart = (safePage - 1) * safePageSize;
  const globalEnd = Math.min(globalStart + safePageSize, safeTotal);
  const chunkIndex = Math.floor(globalStart / safeChunkSize);
  const chunkOffset = chunkIndex * safeChunkSize;
  const localStart = globalStart - chunkOffset;
  const localEnd = localStart + safePageSize;

  return {
    page: safePage,
    pageSize: safePageSize,
    total: safeTotal,
    totalPages,
    globalStart,
    globalEnd,
    rangeStart: safeTotal === 0 ? 0 : globalStart + 1,
    rangeEnd: safeTotal === 0 ? 0 : globalEnd,
    chunkIndex,
    chunkOffset,
    localStart,
    localEnd,
  };
}

export function sliceChunkForPage<T>(
  chunkItems: readonly T[] | undefined,
  page: number,
  pageSize: number,
  chunkSize: number = API_CHUNK_SIZE,
): T[] {
  if (!chunkItems || chunkItems.length === 0) {
    return [];
  }
  const safePageSize = Math.max(1, Math.floor(pageSize));
  const safeChunkSize = Math.max(1, Math.floor(chunkSize));
  const safePage = Math.max(1, Math.floor(page));
  const globalStart = (safePage - 1) * safePageSize;
  const chunkOffset = Math.floor(globalStart / safeChunkSize) * safeChunkSize;
  const localStart = globalStart - chunkOffset;
  return chunkItems.slice(localStart, localStart + safePageSize);
}

export type PageNumberToken = number | "ellipsis";

export function buildPageNumbers(currentPage: number, totalPages: number): PageNumberToken[] {
  const safeTotal = Math.max(1, Math.floor(totalPages));
  const safeCurrent = Math.min(Math.max(1, Math.floor(currentPage)), safeTotal);

  if (safeTotal <= 7) {
    return Array.from({ length: safeTotal }, (_, i) => i + 1);
  }

  const wanted = new Set<number>([1, safeTotal]);
  for (let p = safeCurrent - 1; p <= safeCurrent + 1; p += 1) {
    if (p >= 1 && p <= safeTotal) {
      wanted.add(p);
    }
  }
  if (safeCurrent <= 3) {
    wanted.add(2);
    wanted.add(3);
    wanted.add(4);
  }
  if (safeCurrent >= safeTotal - 2) {
    wanted.add(safeTotal - 3);
    wanted.add(safeTotal - 2);
    wanted.add(safeTotal - 1);
  }

  const sorted = Array.from(wanted).sort((a, b) => a - b);
  const tokens: PageNumberToken[] = [];
  for (let i = 0; i < sorted.length; i += 1) {
    const num = sorted[i];
    if (i > 0) {
      const prev = sorted[i - 1];
      if (num - prev === 2) {
        tokens.push(prev + 1);
      } else if (num - prev > 2) {
        tokens.push("ellipsis");
      }
    }
    tokens.push(num);
  }
  return tokens;
}
