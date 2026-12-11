// Screenshots of the showcase site for the README and the mod listing: 1920x1080 PNGs, a
// 1280x720 viewport at 1.5x so the 1100px-wide site fills the frame. See SKILL.md beside this
// file for seeding the showcase it expects (on :8091, with the world id below).
//   node capture.js <puppeteer dir> <chrome> <out dir>
const [, , pupDir, chrome, outDir] = process.argv;
const puppeteer = require(pupDir);

const base = "http://localhost:8091";
const world = `${base}/worlds/4f2a9c7e-1d3b-4a8e-b5c6-2e7f9a1b3c5d`;
const shots = [
  { file: "adventurers.png", url: `${world}/players` },
  { file: "player.png", url: `${world}/players/Aldric_Stone` },
  { file: "accolades.png", url: `${world}/accolades` },
  // The map is taller than the frame: scroll so all of it shows, just under the top edge.
  { file: "map.png", url: `${world}/map`, scrollTo: ".map-frame" },
  // The realm's founding is the Chronicle's most varied stretch: the first page back in time, its
  // oldest entries at the bottom of the frame.
  { file: "chronicle.png", url: `${world}/chronicle`, oldest: true },
  { file: "sessions.png", url: `${world}/sessions` },
  { file: "realms.png", url: `${base}/` },
];

(async () => {
  const browser = await puppeteer.launch({ executablePath: chrome, args: ["--no-sandbox"], headless: true });
  const page = await browser.newPage();
  await page.setViewport({ width: 1280, height: 720, deviceScaleFactor: 1.5 });
  await page.emulateMediaFeatures([{ name: "prefers-color-scheme", value: "light" }]);
  for (const s of shots) {
    await page.goto(s.url, { waitUntil: "load" });
    await page.evaluate(() => document.fonts.ready);
    // Let the live stream deliver its first update (vitals, map positions, tab counts).
    await new Promise((r) => setTimeout(r, 3000));
    if (s.oldest) {
      for (;;) {
        const older = await page.$$eval(".chronicle-nav a", (as) => as.map((a) => a.href).find((h) => h.includes("before=")));
        if (!older) break;
        await page.goto(older, { waitUntil: "load" });
      }
      // The founding of the Saltmarsh Traders at the bottom: above it, the other factions are
      // founded and joined, players arrive, and titles change hands.
      await page.evaluate(() => {
        const entries = [...document.querySelectorAll(".chronicle-entry")];
        const anchor = entries.find((e) => e.innerText.includes("founded") && e.innerText.includes("Saltmarsh")) || entries.pop();
        window.scrollTo(0, anchor.getBoundingClientRect().bottom + window.scrollY - window.innerHeight + 24);
      });
      await new Promise((r) => setTimeout(r, 300));
    }
    if (s.scrollTo) {
      await page.evaluate((sel) => {
        const el = document.querySelector(sel);
        window.scrollTo(0, el.getBoundingClientRect().top + window.scrollY - 16);
      }, s.scrollTo);
      await new Promise((r) => setTimeout(r, 300));
    }
    await page.screenshot({ path: `${outDir}/${s.file}`, type: "png" });
    console.log("saved", s.file);
  }
  await browser.close();
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
