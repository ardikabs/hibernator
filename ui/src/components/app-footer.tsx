import { PRODUCT_NAME } from "@/lib/brand";
import { ThemeSwitcher } from "./theme-switcher";

export function AppFooter() {
  return (
    <footer className="app-footer">
      <div className="app-footer__inner">
        <span className="app-footer__name">{PRODUCT_NAME}</span>
        <ThemeSwitcher />
      </div>
    </footer>
  );
}
