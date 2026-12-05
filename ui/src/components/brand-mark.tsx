import { PRODUCT_NAME } from "@/lib/brand";

// The moon-and-star mark from src/app/icon.svg, drawn inline so it sits on the night band
// without an extra request. Keep the two in step.
export function BrandGlyph() {
  return (
    <svg className="brand-mark__glyph" viewBox="0 0 64 64" width="22" height="22" aria-hidden="true">
      <defs>
        <mask id="brand-glyph-bite">
          <rect width="64" height="64" fill="#fff" />
          <circle cx="38" cy="26" r="16" fill="#000" />
        </mask>
      </defs>
      <circle cx="32" cy="32" r="32" fill="#14304f" />
      <circle cx="29" cy="35" r="19" fill="#f6d97a" mask="url(#brand-glyph-bite)" />
      <path d="M47 10l2 5.5 5.5 2-5.5 2-2 5.5-2-5.5-5.5-2 5.5-2z" fill="#f6d97a" />
    </svg>
  );
}

export function BrandMarkContent() {
  return (
    <>
      <BrandGlyph />
      <span>{PRODUCT_NAME}</span>
    </>
  );
}
