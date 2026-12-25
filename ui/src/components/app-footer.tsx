import { formatDisplayVersion, PRODUCT_NAME, UI_VERSION } from "@/lib/brand";
import { ThemeSwitcher } from "./theme-switcher";

export interface AppFooterProps {
  /** Overrides the displayed UI version (primarily for tests). Defaults to UI_VERSION. */
  version?: string;
}

export function AppFooter({ version }: AppFooterProps = {}) {
  const displayVersion = version !== undefined ? formatDisplayVersion(version) : UI_VERSION;
  return (
    <footer className="app-footer">
      <div className="app-footer__inner">
        <span className="app-footer__name">
          {PRODUCT_NAME} <span className="app-footer__version">{displayVersion}</span>
        </span>
        <ThemeSwitcher />
      </div>
    </footer>
  );
}
