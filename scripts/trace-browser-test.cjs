const assert = require("node:assert/strict");
const {resolve} = require("node:path");
const {pathToFileURL} = require("node:url");
const {chromium} = require("playwright");

async function test(browser, url) {
  const page = await browser.newPage({viewport: {width: 1440, height: 900}, hasTouch: true});
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("console", message => {
    if (message.type() === "error") errors.push(message.text());
  });
  await page.goto(url);
  const {events, header} = JSON.parse(await page.locator("#trace-data").textContent());
  const chart = page.locator("#chart");
  const addressRange = () => page.evaluate(() => location.hash);
  // The chart reserves these CSS pixels for lane labels and right padding.
  async function point(ms) {
    const box = await chart.boundingBox();
    return {x: box.x + 76 + ms / header.duration_ms * (box.width - 88), y: box.y + 107};
  }
  async function drag(from, to) {
    const a = await point(from), b = await point(to);
    await page.mouse.move(a.x, a.y);
    await page.mouse.down();
    await page.mouse.move(b.x, b.y, {steps: 8});
    await page.mouse.up();
  }
  async function checkRows(expected) {
    const indices = await page.locator("#events .event:not([hidden]) .row-button").evaluateAll(
      buttons => buttons.map(button => Number(button.dataset.index))
    );
    assert.deepEqual(indices, expected);
    assert.equal(await page.locator("#count").textContent(), expected.length + " of " + events.length + " events");
  }
  async function checkHint(maxLines) {
    const lines = await page.locator("#chart-help").evaluate(hint =>
      hint.getBoundingClientRect().height / parseFloat(getComputedStyle(hint).lineHeight)
    );
    assert.ok(lines >= 1 && lines <= maxLines, "hint takes " + lines + " lines");
  }
  const all = events.map((_, i) => i);
  const shortcuts = page.locator("#shortcuts > summary");
  const shortcutList = page.locator("#chart-shortcuts");
  await checkRows(all);
  await checkHint(1);

  await drag(26000, 185000);
  const hash = await addressRange();
  assert.match(hash, /^#range=\d+-\d+$/);
  const [start, end] = hash.slice("#range=".length).split("-").map(Number);
  assert.ok(Math.abs(start - 26000) < 1000 && Math.abs(end - 185000) < 1000, hash);
  const selected = all.filter(i => {
    const event = events[i];
    return event.offset_ms != null && event.offset_ms <= end &&
      event.offset_ms + (event.call?.duration_ms ?? 0) >= start;
  });
  assert.ok(selected.length > 0 && selected.length < all.length);
  assert.ok(selected.some(i => events[i].offset_ms < start), "fixture covers a tool call crossing the left edge");
  await checkRows(selected);
  const summary = await page.locator("#range-summary").textContent();
  assert.match(summary, /tool calls.*1 file written.*output tokens/);
  assert.doesNotMatch(summary, /\bevents?\b/);
  assert.match(await page.locator("#range-times").textContent(), /AM EDT/);

  const firstRowTop = async () => (await page.locator("#events .event:not([hidden])").first().boundingBox()).y;
  const rowTopBeforeShortcuts = await firstRowTop();
  await shortcuts.click();
  assert.equal(await shortcutList.isVisible(), true);
  assert.equal(await firstRowTop(), rowTopBeforeShortcuts);
  await page.keyboard.press("Escape");
  assert.equal(await shortcutList.isVisible(), false);
  assert.equal(await shortcuts.evaluate(el => el === document.activeElement), true);
  assert.equal(await addressRange(), hash);
  await page.keyboard.press("Enter");
  assert.equal(await shortcutList.isVisible(), true);
  await page.locator("#events-title").click();
  assert.equal(await shortcutList.isVisible(), false);
  assert.equal(await firstRowTop(), rowTopBeforeShortcuts);

  await page.locator("#clock-format").selectOption("24");
  assert.match(await page.locator("#range-times").textContent(), /10:\d\d:\d\d EDT/);

  await page.locator("#kind-filter").selectOption("tool");
  await checkRows(selected.filter(i => events[i].kind === "tool"));
  const query = "./internal/store -count=1";
  const searched = selected.filter(i => events[i].call?.input.includes(query));
  assert.equal(searched.length, 1);
  await page.locator("#search").fill(query);
  await page.waitForFunction(count => document.querySelector("#count").textContent === count,
    searched.length + " of " + events.length + " events");
  await checkRows(searched);
  await page.locator("#search").fill("");
  await page.locator("#kind-filter").selectOption("");
  await page.locator("#writes-only").click();
  await checkRows(selected.filter(i => events[i].kind === "write"));
  await page.locator("#writes-only").click();
  await checkRows(selected);

  await page.reload();
  assert.equal(await addressRange(), hash);
  await checkRows(selected);
  await page.locator("#clear-range").click();
  assert.equal(await addressRange(), "");
  await checkRows(all);

  // This point sits in the axis, outside every mark's lane.
  const target = events.findIndex(event => event.kind === "output" && event.offset_ms > 275000);
  const at = await point(events[target].offset_ms);
  const cursor = page.locator("#chart-cursor");
  const previous = await cursor.textContent();
  await page.mouse.click(at.x, at.y);
  assert.notEqual(await cursor.textContent(), previous);
  assert.equal(await cursor.textContent(), "at 6:18.0");
  const row = page.locator('[data-index="' + target + '"]');
  const rowElapsed = await row.locator(".row-times .mono").textContent();
  assert.equal(await cursor.textContent(), "at " + rowElapsed);
  assert.equal(await row.getAttribute("aria-expanded"), "true");
  const rowTop = (await row.boundingBox()).y;
  const column = await page.locator(".column-head").boundingBox();
  assert.ok(Math.abs(rowTop - column.y - column.height) <= 2, "jump aligns the row beneath the column header");

  await page.keyboard.press("Shift+ArrowRight");
  assert.match(await addressRange(), /^#range=/);
  const nextElapsed = await page.locator("#events .event.current .row-times .mono").textContent();
  assert.equal(await cursor.textContent(), "at " + nextElapsed);
  assert.equal((await page.locator("#range-times").textContent()).split(" (")[0],
    rowElapsed.split(".")[0] + " to " + nextElapsed.split(".")[0]);
  await page.keyboard.press("Enter");
  assert.equal(await page.locator("#reset").isEnabled(), true);
  await page.keyboard.press("Escape");
  await checkRows(all);
  await page.locator("#reset").click();

  await drag(26000, 185000);
  const edge = await point(185000);
  await page.mouse.move(edge.x, edge.y);
  assert.equal(await chart.evaluate(el => getComputedStyle(el).cursor), "col-resize");
  await drag(185000, 210000);
  const resized = await addressRange();
  assert.notEqual(resized, hash);
  const middle = await point(100000);
  await page.mouse.move(middle.x, middle.y);
  assert.equal(await chart.evaluate(el => getComputedStyle(el).cursor), "grab");
  await drag(100000, 160000);
  const moved = await addressRange();
  assert.notEqual(moved, resized);
  const doubleClick = await point(200000);
  await page.mouse.dblclick(doubleClick.x, doubleClick.y);
  await checkRows(all);
  await drag(26000, 185000);
  const outside = await point(400000);
  await page.mouse.click(outside.x, outside.y);
  await checkRows(all);
  assert.equal(await addressRange(), "");

  const endOfChart = await point(header.duration_ms);
  await page.mouse.click(endOfChart.x, endOfChart.y);
  // The demo ends with an output and a usage record at the same time.
  await page.keyboard.press("ArrowRight");
  const last = page.locator("#events .event.current .row-button");
  assert.equal(await last.getAttribute("data-index"), String(events.length - 1));
  const lastTop = (await last.boundingBox()).y;
  const pinned = await page.locator("#pinned").boundingBox();
  assert.ok(Math.abs(lastTop - pinned.y - pinned.height) <= 2, "last event also aligns beneath the headers");

  for (const [width, height, minimum] of [[1440, 900, 580], [1280, 720, 420]]) {
    await page.setViewportSize({width, height});
    for (const suffix of ["", hash]) {
      await page.goto(url + "#range=bad");
      await page.reload();
      await checkRows(all);
      if (suffix) {
        await page.goto(url + suffix);
        await checkRows(selected);
      }
      const available = await page.evaluate(() => {
        window.scrollTo(0, document.querySelector("#pinned").getBoundingClientRect().top + window.scrollY + 50);
        return Math.floor(innerHeight - document.querySelector(".column-head").getBoundingClientRect().bottom);
      });
      assert.ok(available >= minimum, width + "×" + height + " with " + (suffix ? "a range" : "no range") + " has " + available + "px");
      console.log(width + "×" + height + ", " + (suffix ? "with range" : "full trace") + ": " + available + "px for events");
    }
  }

  await page.setViewportSize({width: 390, height: 844});
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 390);
  await checkHint(2);
  await shortcuts.tap();
  assert.equal(await shortcutList.isVisible(), true);
  await page.locator("#events-title").tap();
  assert.equal(await shortcutList.isVisible(), false);
  await page.goto(url + "#range=127600-128280");
  assert.match(await page.locator("#range-summary").textContent(), /\b1 tool call · 1 file written\b/);
  await page.locator("#files-toggle").click();
  const file = page.locator("#files .file").first();
  await file.locator(":scope > summary").click();
  await file.locator(".file-write > summary").first().click();
  await file.getByRole("button", {name: "Go to event"}).first().click();
  assert.equal(await page.locator("#files-panel").isVisible(), false);
  assert.equal(await page.locator("#events .current .row-button").getAttribute("aria-expanded"), "true");
  assert.deepEqual(errors, []);
}

async function main() {
  const url = pathToFileURL(resolve(process.argv[2])).href;
  const browser = await chromium.launch({executablePath: process.env.CHROME_BIN || "/usr/bin/google-chrome"});
  try {
    await test(browser, url);
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
