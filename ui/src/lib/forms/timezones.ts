// IANA timezone helpers for the console: the list of zones, search, validation and offsets.

export const COMMON_TIMEZONES: readonly string[] = [
  "UTC",
  "Asia/Jakarta",
  "Asia/Singapore",
  "Asia/Tokyo",
  "Europe/London",
  "Europe/Berlin",
  "America/New_York",
  "America/Chicago",
  "America/Los_Angeles",
];

const DEFAULT_SEARCH_LIMIT = 50;

type ZoneSource = () => readonly string[] | undefined;

function intlZones(): readonly string[] | undefined {
  const supported = (Intl as unknown as { supportedValuesOf?: (key: string) => string[] }).supportedValuesOf;
  if (typeof supported !== "function") {
    return undefined;
  }
  try {
    return supported("timeZone");
  } catch {
    return undefined;
  }
}

let cachedZones: readonly string[] | null = null;

/** Every zone the browser knows, plus UTC (which supportedValuesOf may leave out). */
export function listTimezones(source: ZoneSource = intlZones): readonly string[] {
  const useCache = source === intlZones;
  if (useCache && cachedZones) {
    return cachedZones;
  }
  const zones = source();
  const result = zones && zones.length > 0 ? Array.from(new Set(["UTC", ...zones])) : [...COMMON_TIMEZONES];
  if (useCache) {
    cachedZones = result;
  }
  return result;
}

// Names in Go's tzdata (aliases and legacy names) that Intl.supportedValuesOf leaves out, so
// their exact spelling is known. Taken from Go's lib/time/zoneinfo.zip, minus "Factory".
const ALIAS_ZONES: readonly string[] = [
  "Africa/Asmara Africa/Timbuktu America/Argentina/Buenos_Aires America/Argentina/Catamarca",
  "America/Argentina/ComodRivadavia America/Argentina/Cordoba America/Argentina/Jujuy",
  "America/Argentina/Mendoza America/Atikokan America/Atka America/Ensenada America/Fort_Wayne",
  "America/Indiana/Indianapolis America/Kentucky/Louisville America/Knox_IN America/Montreal",
  "America/Nipigon America/Nuuk America/Pangnirtung America/Porto_Acre America/Rainy_River",
  "America/Rosario America/Santa_Isabel America/Shiprock America/Thunder_Bay America/Virgin",
  "America/Yellowknife Antarctica/South_Pole Asia/Ashkhabad Asia/Choibalsan Asia/Chongqing",
  "Asia/Chungking Asia/Dacca Asia/Harbin Asia/Ho_Chi_Minh Asia/Istanbul Asia/Kashgar Asia/Kathmandu",
  "Asia/Kolkata Asia/Macao Asia/Tel_Aviv Asia/Thimbu Asia/Ujung_Pandang Asia/Ulan_Bator Asia/Yangon",
  "Atlantic/Faroe Atlantic/Jan_Mayen Australia/ACT Australia/Canberra Australia/Currie Australia/LHI",
  "Australia/North Australia/NSW Australia/Queensland Australia/South Australia/Tasmania",
  "Australia/Victoria Australia/West Australia/Yancowinna Brazil/Acre Brazil/DeNoronha Brazil/East",
  "Brazil/West Canada/Atlantic Canada/Central Canada/Eastern Canada/Mountain Canada/Newfoundland",
  "Canada/Pacific Canada/Saskatchewan Canada/Yukon CET Chile/Continental Chile/EasterIsland CST6CDT",
  "Cuba EET Egypt Eire EST EST5EDT Etc/GMT Etc/GMT-0 Etc/GMT-1 Etc/GMT-10 Etc/GMT-11 Etc/GMT-12",
  "Etc/GMT-13 Etc/GMT-14 Etc/GMT-2 Etc/GMT-3 Etc/GMT-4 Etc/GMT-5 Etc/GMT-6 Etc/GMT-7 Etc/GMT-8",
  "Etc/GMT-9 Etc/GMT+0 Etc/GMT+1 Etc/GMT+10 Etc/GMT+11 Etc/GMT+12 Etc/GMT+2 Etc/GMT+3 Etc/GMT+4",
  "Etc/GMT+5 Etc/GMT+6 Etc/GMT+7 Etc/GMT+8 Etc/GMT+9 Etc/GMT0 Etc/Greenwich Etc/UCT Etc/Universal",
  "Etc/UTC Etc/Zulu Europe/Belfast Europe/Kyiv Europe/Nicosia Europe/Tiraspol Europe/Uzhgorod",
  "Europe/Zaporozhye GB GB-Eire GMT GMT-0 GMT+0 GMT0 Greenwich Hongkong HST Iceland Iran Israel Jamaica",
  "Japan Kwajalein Libya MET Mexico/BajaNorte Mexico/BajaSur Mexico/General MST MST7MDT Navajo NZ",
  "NZ-CHAT Pacific/Chuuk Pacific/Johnston Pacific/Kanton Pacific/Pohnpei Pacific/Samoa Pacific/Yap",
  "Poland Portugal PRC PST8PDT ROC ROK Singapore Turkey UCT Universal US/Alaska US/Aleutian US/Arizona",
  "US/Central US/East-Indiana US/Eastern US/Hawaii US/Indiana-Starke US/Michigan US/Mountain US/Pacific",
  "US/Samoa W-SU WET Zulu",
].join(" ").split(" ");

let spellings: Map<string, string> | null = null;

/** The one correct spelling of each known zone name, keyed by its lower-case form. */
function knownSpelling(tz: string): string | undefined {
  if (!spellings) {
    spellings = new Map();
    for (const name of [...listTimezones(), ...ALIAS_ZONES]) {
      spellings.set(name.toLowerCase(), name);
    }
  }
  return spellings.get(tz.toLowerCase());
}

const validity = new Map<string, boolean>();

/**
 * True when the name is a timezone the controller can load. Names are case- and space-exact.
 *
 * Intl accepts aliases (Asia/Kolkata, Etc/UTC, US/Pacific) and so does Go's time.LoadLocation,
 * so any name Intl resolves is accepted. But Intl matches names case-insensitively and Go does
 * not, and Intl's resolved name cannot reveal the input's case for an alias (asia/kolkata
 * resolves to Asia/Calcutta). So the spelling is checked against the known zone names; a name
 * neither list knows must at least start every segment with a capital, as all IANA names do.
 */
export function isValidTimezone(tz: string): boolean {
  if (!tz || tz !== tz.trim()) {
    return false;
  }
  const known = validity.get(tz);
  if (known !== undefined) {
    return known;
  }
  let ok: boolean;
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: tz });
    const spelling = knownSpelling(tz);
    ok = spelling !== undefined ? spelling === tz : tz.split("/").every((segment) => /^[A-Z]/.test(segment));
  } catch {
    ok = false;
  }
  validity.set(tz, ok);
  return ok;
}

const formatters = new Map<string, Intl.DateTimeFormat>();

function partsFormatter(tz: string): Intl.DateTimeFormat {
  let formatter = formatters.get(tz);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat("en-US", {
      timeZone: tz,
      hourCycle: "h23",
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
    formatters.set(tz, formatter);
  }
  return formatter;
}

export interface WallClock {
  year: number;
  month: number; // 1-12
  day: number;
  hour: number;
  minute: number;
  second: number;
  /** 0 = Sunday ... 6 = Saturday */
  weekday: number;
}

/** The wall-clock reading in a zone at an instant. */
export function wallClockAt(tz: string, instantMs: number): WallClock {
  const parts = partsFormatter(tz).formatToParts(new Date(instantMs));
  const get = (type: Intl.DateTimeFormatPartTypes) => Number(parts.find((p) => p.type === type)?.value ?? 0);
  const year = get("year");
  const month = get("month");
  const day = get("day");
  return {
    year,
    month,
    day,
    hour: get("hour"),
    minute: get("minute"),
    second: get("second"),
    weekday: new Date(Date.UTC(year, month - 1, day)).getUTCDay(),
  };
}

/** Minutes east of UTC in effect in a zone at an instant. */
export function offsetMinutes(tz: string, instantMs: number): number {
  const wall = wallClockAt(tz, instantMs);
  const asUtc = Date.UTC(wall.year, wall.month - 1, wall.day, wall.hour, wall.minute, wall.second);
  const wholeSeconds = Math.floor(instantMs / 1000) * 1000;
  return Math.round((asUtc - wholeSeconds) / 60000);
}

export function formatOffset(minutes: number): string {
  if (minutes === 0) {
    return "UTC";
  }
  const sign = minutes > 0 ? "+" : "-";
  const abs = Math.abs(minutes);
  const hours = Math.floor(abs / 60);
  const rest = abs % 60;
  return `UTC${sign}${hours}${rest ? `:${String(rest).padStart(2, "0")}` : ""}`;
}

function normalize(value: string): string {
  return value.toLowerCase().replace(/[\s/_-]+/g, " ").trim();
}

/**
 * Ranks zones against what was typed: an exact match first, then zones where a part of the
 * name starts with the query, then zones that contain it anywhere. Ties keep list order.
 */
export function searchTimezones(
  query: string,
  zones: readonly string[],
  limit = DEFAULT_SEARCH_LIMIT,
): string[] {
  const q = normalize(query);
  if (!q) {
    return COMMON_TIMEZONES.filter((tz) => zones.includes(tz)).slice(0, limit);
  }

  const exact: string[] = [];
  const prefix: string[] = [];
  const contains: string[] = [];
  for (const tz of zones) {
    const name = normalize(tz);
    if (name === q) {
      exact.push(tz);
    } else if (` ${name}`.includes(` ${q}`)) {
      prefix.push(tz);
    } else if (name.includes(q)) {
      contains.push(tz);
    }
  }
  return [...exact, ...prefix, ...contains].slice(0, limit);
}
