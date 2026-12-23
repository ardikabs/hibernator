// Renders the favicon files in public/ from public/icon.svg, the source of truth.
//
//   node scripts/generate-icons.mjs
//
// It uses sharp, which Next.js installs on supported platforms, so there is no extra
// dependency. Run it after changing icon.svg and commit the generated files:
//   public/favicon.ico   16, 32 and 48 px, for browsers that ignore SVG icons
//   public/apple-icon.png 180 px, full-bleed because iOS rounds the corners itself
import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import sharp from "sharp";

const publicDir = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "public");
const svg = await readFile(path.join(publicDir, "icon.svg"));

// An ICO file is a small directory in front of PNG images, which every current browser reads.
function packIco(images) {
  const header = Buffer.alloc(6);
  header.writeUInt16LE(1, 2); // type: icon
  header.writeUInt16LE(images.length, 4);

  const entries = Buffer.alloc(16 * images.length);
  let offset = header.length + entries.length;
  images.forEach(({ size, data }, i) => {
    const at = i * 16;
    entries.writeUInt8(size, at); // width
    entries.writeUInt8(size, at + 1); // height
    entries.writeUInt16LE(1, at + 4); // colour planes
    entries.writeUInt16LE(32, at + 6); // bits per pixel
    entries.writeUInt32LE(data.length, at + 8);
    entries.writeUInt32LE(offset, at + 12);
    offset += data.length;
  });
  return Buffer.concat([header, entries, ...images.map((image) => image.data)]);
}

const sizes = [16, 32, 48];
const images = [];
for (const size of sizes) {
  const data = await sharp(svg, { density: 384 }).resize(size, size).png({ compressionLevel: 9 }).toBuffer();
  images.push({ size, data });
}
await writeFile(path.join(publicDir, "favicon.ico"), packIco(images));

// The disc has transparent corners. iOS fills them black, so draw the mark on the navy
// background instead and let the system apply its own rounding.
const padding = 24;
const inner = 180 - padding * 2;
const mark = await sharp(svg, { density: 576 }).resize(inner, inner).png().toBuffer();
await sharp({ create: { width: 180, height: 180, channels: 4, background: "#14304f" } })
  .composite([{ input: mark, left: padding, top: padding }])
  .png({ compressionLevel: 9 })
  .toFile(path.join(publicDir, "apple-icon.png"));

console.log("wrote favicon.ico and apple-icon.png");
