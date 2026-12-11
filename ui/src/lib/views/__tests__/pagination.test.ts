import { describe, expect, it } from "vitest";
import {
  API_CHUNK_SIZE,
  DEFAULT_PAGE_SIZE,
  PAGE_SIZE_OPTIONS,
  buildPageNumbers,
  computePageWindow,
  sliceChunkForPage,
} from "@/lib/views/pagination";

describe("pagination view helpers", () => {
  it("exposes expected defaults and page size options", () => {
    expect(API_CHUNK_SIZE).toBe(100);
    expect(DEFAULT_PAGE_SIZE).toBe(25);
    expect(PAGE_SIZE_OPTIONS).toEqual([25, 50, 100]);
  });

  describe("computePageWindow", () => {
    it("maps pages 1..4 at 25/page onto chunk 0 and page 5 onto chunk 1", () => {
      const p1 = computePageWindow(1, 25, 250);
      expect(p1).toMatchObject({
        page: 1,
        totalPages: 10,
        rangeStart: 1,
        rangeEnd: 25,
        chunkIndex: 0,
        chunkOffset: 0,
        localStart: 0,
        localEnd: 25,
      });

      const p4 = computePageWindow(4, 25, 250);
      expect(p4).toMatchObject({
        page: 4,
        rangeStart: 76,
        rangeEnd: 100,
        chunkIndex: 0,
        chunkOffset: 0,
        localStart: 75,
        localEnd: 100,
      });

      const p5 = computePageWindow(5, 25, 250);
      expect(p5).toMatchObject({
        page: 5,
        rangeStart: 101,
        rangeEnd: 125,
        chunkIndex: 1,
        chunkOffset: 100,
        localStart: 0,
        localEnd: 25,
      });
    });

    it("clamps out-of-range pages and handles partial final pages", () => {
      const last = computePageWindow(99, 25, 42);
      expect(last).toMatchObject({
        page: 2,
        totalPages: 2,
        rangeStart: 26,
        rangeEnd: 42,
        chunkIndex: 0,
        localStart: 25,
        localEnd: 50,
      });

      const under = computePageWindow(-3, 50, 120);
      expect(under.page).toBe(1);
      expect(under.rangeStart).toBe(1);
      expect(under.rangeEnd).toBe(50);
    });

    it("handles empty collections safely", () => {
      const empty = computePageWindow(1, 25, 0);
      expect(empty).toMatchObject({
        page: 1,
        totalPages: 1,
        total: 0,
        rangeStart: 0,
        rangeEnd: 0,
        chunkIndex: 0,
        chunkOffset: 0,
      });
    });
  });

  describe("sliceChunkForPage", () => {
    const chunk0 = Array.from({ length: 100 }, (_, i) => i + 1);
    const chunk1 = Array.from({ length: 42 }, (_, i) => i + 101);

    it("slices local pages from chunk 0 at 25, 50, and 100 per page", () => {
      expect(sliceChunkForPage(chunk0, 1, 25)).toEqual(chunk0.slice(0, 25));
      expect(sliceChunkForPage(chunk0, 4, 25)).toEqual(chunk0.slice(75, 100));
      expect(sliceChunkForPage(chunk0, 2, 50)).toEqual(chunk0.slice(50, 100));
      expect(sliceChunkForPage(chunk0, 1, 100)).toEqual(chunk0);
    });

    it("slices local pages from chunk 1 including partial tail", () => {
      expect(sliceChunkForPage(chunk1, 5, 25)).toEqual(chunk1.slice(0, 25));
      expect(sliceChunkForPage(chunk1, 6, 25)).toEqual(chunk1.slice(25, 42));
    });

    it("returns empty array for undefined or empty chunk", () => {
      expect(sliceChunkForPage(undefined, 1, 25)).toEqual([]);
      expect(sliceChunkForPage([], 1, 25)).toEqual([]);
    });
  });

  describe("buildPageNumbers", () => {
    it("renders all pages when totalPages <= 7", () => {
      expect(buildPageNumbers(1, 1)).toEqual([1]);
      expect(buildPageNumbers(3, 5)).toEqual([1, 2, 3, 4, 5]);
      expect(buildPageNumbers(4, 7)).toEqual([1, 2, 3, 4, 5, 6, 7]);
    });

    it("inserts ellipses cleanly without hiding single pages", () => {
      expect(buildPageNumbers(1, 10)).toEqual([1, 2, 3, 4, "ellipsis", 10]);
      expect(buildPageNumbers(4, 10)).toEqual([1, 2, 3, 4, 5, "ellipsis", 10]);
      expect(buildPageNumbers(5, 10)).toEqual([1, "ellipsis", 4, 5, 6, "ellipsis", 10]);
      expect(buildPageNumbers(8, 10)).toEqual([1, "ellipsis", 7, 8, 9, 10]);
      expect(buildPageNumbers(10, 10)).toEqual([1, "ellipsis", 7, 8, 9, 10]);
    });
  });
});
