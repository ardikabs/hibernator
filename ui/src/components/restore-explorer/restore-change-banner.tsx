/** The caution shown above the explorer to people who can change restore data. */
export function RestoreChangeBanner({ canUpdate }: { canUpdate: boolean }) {
  if (!canUpdate) {
    return null;
  }
  return (
    <div className="banner banner--warning" role="note">
      <strong>Changing restore data is rarely needed.</strong> The next wakeup uses exactly what is saved here. A wrong
      change can leave resources down, bring them back with old settings, or put the plan into Error and hold its
      schedule until someone fixes it. Before you change anything, be sure why the saved data is wrong: for example it
      went stale, someone else is changing it, or an earlier error left it incomplete. Left alone, hibernation and
      wakeup handle this data safely on their own.
    </div>
  );
}
