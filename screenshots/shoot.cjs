// The README's pictures, from a running `ccx web`: node shoot.cjs <url> <out dir>
const { chromium } = require("playwright");
const [, , base, out] = process.argv;
const shots = [
  { name: "ccx-sessions", path: "/" },
  { name: "ccx-session", session: true },
  { name: "ccx-step", session: true, at: "1.3", dark: true, open: true },
  { name: "ccx-answers", session: true, answers: true },
];
(async () => {
  const browser = await chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : {});
  for (const s of shots) {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2, colorScheme: s.dark ? "dark" : "light" });
    await page.goto(base + "/", { waitUntil: "networkidle" });
    if (s.session) {
      const href = await page.getAttribute('a:has-text("Retry queue drops jobs")', "href");
      await page.goto(base + href + "?turn=" + (s.at || "1"), { waitUntil: "networkidle" });
      await page.waitForSelector(".step");
    }
    if (s.answers) await page.click('[data-read="answers"]');
    if (s.open) {
      await page.click("[data-act=details]");
      await page.click('[id="step-1.3"] details.work > summary');
      await page.waitForSelector('[id="step-1.3"] .call');
      for (const call of (await page.$$('[id="step-1.3"] .call:not([open]) > summary')).slice(0, 2)) await call.click();
      await page.evaluate(() => document.getElementById("step-1.3").scrollIntoView());
    }
    await page.mouse.move(0, 0);
    await page.waitForTimeout(700);
    await page.screenshot({ path: `${out}/${s.name}.png` });
    await page.close();
  }
  await browser.close();
})();
