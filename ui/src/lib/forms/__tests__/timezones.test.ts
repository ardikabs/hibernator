import { describe, expect, it } from "vitest";
import {
  COMMON_TIMEZONES,
  formatOffset,
  isValidTimezone,
  listTimezones,
  offsetMinutes,
  searchTimezones,
} from "../timezones";

describe("listTimezones", () => {
  it("includes UTC and the browser's IANA zones, without duplicates", () => {
    const zones = listTimezones();
    expect(zones).toContain("UTC");
    expect(zones).toContain("Asia/Jakarta");
    expect(zones).toContain("America/New_York");
    expect(new Set(zones).size).toBe(zones.length);
  });

  it("falls back to the common list when Intl cannot enumerate zones", () => {
    expect(listTimezones(() => undefined)).toEqual(COMMON_TIMEZONES);
  });
});

describe("isValidTimezone", () => {
  it.each(["UTC", "Asia/Jakarta", "America/New_York", "Europe/Berlin"])("accepts %s", (tz) => {
    expect(isValidTimezone(tz)).toBe(true);
  });

  // Aliases and legacy names that Go's time.LoadLocation accepts but Intl canonicalises to
  // another name or leaves out of supportedValuesOf.
  it.each(["Asia/Kolkata", "Asia/Calcutta", "Etc/UTC", "GMT", "US/Pacific", "Etc/GMT+5", "Etc/GMT-14", "EST5EDT", "Europe/Kyiv"])(
    "accepts the alias %s",
    (tz) => {
      expect(isValidTimezone(tz)).toBe(true);
    },
  );

  // Intl matches names case-insensitively; Go does not.
  it.each(["asia/jakarta", "utc", "ASIA/JAKARTA", "asia/kolkata", "Asia/kolkata", "etc/utc", "us/pacific", "Us/Pacific", "etc/gmt+5", "gmt"])(
    "rejects the miscased %j",
    (tz) => {
      expect(isValidTimezone(tz)).toBe(false);
    },
  );

  it.each(["", "  ", "Mars/Olympus", "Asia/Jakarta ", "jakarta"])("rejects %j", (tz) => {
    expect(isValidTimezone(tz)).toBe(false);
  });
});

describe("offsetMinutes and formatOffset", () => {
  const winter = Date.UTC(2026, 0, 15, 12);
  const summer = Date.UTC(2026, 6, 15, 12);

  it("reads the offset in effect at an instant, daylight saving included", () => {
    expect(offsetMinutes("UTC", winter)).toBe(0);
    expect(offsetMinutes("Asia/Jakarta", winter)).toBe(420);
    expect(offsetMinutes("Europe/Berlin", winter)).toBe(60);
    expect(offsetMinutes("Europe/Berlin", summer)).toBe(120);
    expect(offsetMinutes("America/New_York", winter)).toBe(-300);
    expect(offsetMinutes("Asia/Kolkata", winter)).toBe(330);
  });

  it("formats offsets compactly", () => {
    expect(formatOffset(0)).toBe("UTC");
    expect(formatOffset(420)).toBe("UTC+7");
    expect(formatOffset(330)).toBe("UTC+5:30");
    expect(formatOffset(-300)).toBe("UTC-5");
    expect(formatOffset(-210)).toBe("UTC-3:30");
    expect(formatOffset(345)).toBe("UTC+5:45");
  });
});

describe("searchTimezones", () => {
  const zones = listTimezones();

  it("finds a zone from any part of its name", () => {
    expect(searchTimezones("jak", zones)[0]).toBe("Asia/Jakarta");
    expect(searchTimezones("berlin", zones)[0]).toBe("Europe/Berlin");
  });

  it("treats spaces, underscores, slashes and dashes alike", () => {
    expect(searchTimezones("new york", zones)[0]).toBe("America/New_York");
    expect(searchTimezones("new_york", zones)[0]).toBe("America/New_York");
    expect(searchTimezones("america/new", zones)).toContain("America/New_York");
    expect(searchTimezones("port au", zones)).toContain("America/Port-au-Prince");
  });

  it("ignores case", () => {
    expect(searchTimezones("TOKYO", zones)[0]).toBe("Asia/Tokyo");
  });

  it("ranks an exact match first, then name parts that start with the query, then anything containing it", () => {
    const sample = ["Asia/Mutc", "Etc/UTC", "UTC", "Europe/Utcville"];
    expect(searchTimezones("utc", sample)).toEqual(["UTC", "Etc/UTC", "Europe/Utcville", "Asia/Mutc"]);
  });

  it("caps the number of results", () => {
    expect(searchTimezones("a", zones).length).toBeLessThanOrEqual(50);
    expect(searchTimezones("a", zones, 5)).toHaveLength(5);
  });

  it("shows the common zones for an empty query", () => {
    expect(searchTimezones("", zones)).toEqual(COMMON_TIMEZONES.filter((tz) => zones.includes(tz)));
    expect(searchTimezones("   ", zones)).toEqual(COMMON_TIMEZONES.filter((tz) => zones.includes(tz)));
  });

  it("returns nothing when no zone matches", () => {
    expect(searchTimezones("zzzz", zones)).toEqual([]);
  });
});
