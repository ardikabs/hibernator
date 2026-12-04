# Web UI: timezone-aware forms, timezone combobox, timeline hover line

Status: approved 2026-12-03 (tracked as `hib-cw0`).

## Intent

Hibernator Console users are spread across timezones, and the resources they edit each carry their own: a HibernatePlan evaluates its schedule in `spec.schedule.timezone`, and a ScheduleException's windows are read in the timezone of the plan it references. Today the exception form makes operators type validity times in UTC and windows in the plan's zone, while the top Time selector (Both, Plan, Local) only affects how times are displayed. The console should take care of the translation: operators type times in the zone the Time selector picks, and the console turns them into exactly what the resource stores, showing both sides before anything is saved.

## Goals

- The exception form follows the Time selector, knows the selected plan's timezone, and says how it compares with the browser's.
- Exception validity times are typed in that zone and saved as exact RFC3339 UTC.
- Exception windows typed in another zone are converted into the plan's zone, when that conversion is exact.
- Plan windows show their local equivalent.
- The plan form's timezone field becomes a searchable combobox.
- The fleet timeline shows a dashed line under the pointer with the time it points at.

## Non-goals

- No change to the CRDs, the API or the controller. What gets stored is unchanged; only how it is entered and shown changes.
- No conversion of plan windows (see below).
- No timezone handling for other fields (lead time and durations are zone-free).

## Anti-goals

- A saved resource that differs from what the operator saw in the form. Every conversion is shown, as the stored value, before saving, and the YAML preview is the stored spec.
- A silent approximation. If a conversion is not exact, the console says so and does not save it.

## How the scheduler reads windows

`internal/scheduler/windows.go` turns a window into two cron expressions on the same days: the hibernate cron fires at `start` on each listed day, the wake cron fires at `end` on each listed day. Windows are evaluated one by one and OR-combined. This decides what an exact conversion is: moving a window into another zone shifts `start` and `end` by the same offset, but each may cross midnight on its own. If both move by the same number of days (or the window runs every day), the converted window fires exactly the same events. If they move by different numbers of days, no single window, and no OR-combination of windows, reproduces the original events, because the hibernate and wake days would have to differ.

## Approach

### Exception form

- Entry zone, decided by the Time selector: Plan uses the selected plan's timezone; Local uses the browser's; Both uses the plan's and echoes the local time under each field. With no plan picked from the list (or a plan typed by hand that the console cannot find), validity times use the browser's zone, and the form says so; windows stay in the plan's own zone because there is nothing to convert to.
- Once a plan is picked, the form shows "This plan runs on Europe/Berlin (UTC+1). You're on Asia/Jakarta (UTC+7).", with offsets at the start of the validity period, or that the zones match.
- Valid From and Valid Until are typed in the entry zone and saved as RFC3339 UTC. Each shows the stored UTC value. Editing an existing exception shows the stored instants in the entry zone. Changing the entry zone (switching plans or the selector) keeps the instants and re-renders them.
- Windows are typed in the entry zone. When it differs from the plan's zone, each window is converted on save using the offset between the two zones at the start of the validity period, shifting the days when the conversion crosses midnight. Each window shows what will be stored ("= 16:00 to 23:00 Europe/Berlin, MON to FRI").
- A window whose start and end would move by different numbers of days cannot be stored exactly. The form says why and offers to type that window in the plan's zone instead. That window then stays in the plan's zone.
- If the offset between the two zones changes during the validity period (a daylight-saving change in either zone), the form warns, naming the date, because converted windows are only exact up to that date.
- When editing, stored windows are shown in the entry zone if that is exact, otherwise in the plan's zone with a note. Converting into the entry zone and back gives back the stored window exactly.
- The YAML preview is built from the stored values.

### Plan form

- Windows are always typed in the plan's own timezone, the field right above them. A plan repeats with no end date, so converting from the operator's zone would drift by an hour at every daylight-saving change that the two zones do not share. An exception is bounded by its validity period, which is why its windows can be converted and a plan's cannot.
- Each window shows its local equivalent, with hibernate and wake times and days given separately, since they can fall on different days locally. If the two zones' offset changes within the next year, a note says from when the local equivalent shifts.
- A new plan defaults its timezone to the browser's when the selector is Local, until the operator picks one. An existing plan's timezone is never changed.

### Timezone combobox

- A reusable WAI-ARIA 1.2 combobox: free typing, a filtered listbox, ArrowUp and ArrowDown, Enter selects, Escape closes, `aria-activedescendant`, and mouse selection.
- Zones come from `Intl.supportedValuesOf("timeZone")` plus `UTC`, falling back to a short built-in list. Matching ignores case and treats `/`, `_`, `-` and spaces alike, ranked exact match, then the start of a name part, then anywhere, capped at 50 results. Each option shows its current UTC offset.
- A value that is not a timezone the browser knows shows an inline error and blocks saving.

### Timeline hover line

- While the pointer is over the schedule tracks, a dashed moonlight line follows it across every row, with a label at the top giving the time under the pointer. The solid lantern line stays as "now", and the segment banner is unchanged.
- The label uses the zone the selector picks: Local uses the browser's zone; Plan uses the plans' zone when every visible plan shares one, otherwise the browser's zone, and the label says so; Both shows the shared plan zone and the local time.

## Calls made by the builder

- Daylight-saving gaps: a wall time that does not exist in the entry zone (clocks jump forward) is rejected with a message naming the zone, not shifted. A wall time that exists twice (clocks go back) resolves to the earlier instant.
- The offset used for window conversion is the one at Valid From. Later offset changes inside the validity period produce the warning, not a second conversion.
- An inexact window offered for plan-zone entry is pre-filled by converting its start time and days, and the form shows the end days that conversion implies so the operator can check them.
- Offsets display as `UTC+7`, `UTC+5:30`, `UTC-3`, and `UTC` for zero.
- The empty combobox query shows a short list of common zones.
- Offset-change detection scans day by day and then narrows to the minute, up to two years ahead.
