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
  await page.locator("#files .file:not([hidden]) .file-pick").first().click();
  assert.equal(await page.locator("#files-panel").isVisible(), false);
  assert.equal(await page.locator("#file-chip").isVisible(), true);
  assert.match(await addressRange(), /^#range=127600-128280&file=internal%2Fstore%2Flist\.go$/);
  const listWrite = events.findIndex(event => event.write?.path.endsWith("/store/list.go"));
  await checkRows([events.findIndex(event => event.id === events[listWrite].write.call_event), listWrite]);
  assert.deepEqual(errors, []);
}

// The long staged session: about 60 files over 37 minutes, written by scripts/make-long-session.py.
async function testFiles(browser, url) {
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("console", message => {
    if (message.type() === "error") errors.push(message.text());
  });
  await page.goto(url);
  const {events, header, diffs, paths} = JSON.parse(await page.locator("#trace-data").textContent());
  const shown = path => paths[path] ?? path;
  const files = new Map();
  events.forEach((event, i) => {
    if (!event.write) return;
    if (!files.has(event.write.path)) files.set(event.write.path, {path: event.write.path, writes: [], calls: new Set(), lines: 0});
    const file = files.get(event.write.path);
    file.writes.push(i);
    file.calls.add(event.write.call_event);
    file.lines += (diffs[event.id].added ?? 0) + (diffs[event.id].removed ?? 0);
  });
  assert.ok(files.size >= 50 && events.filter(event => event.write).length >= 150, "the long fixture is long");
  const fileEvents = file => events.flatMap((event, i) => file.writes.includes(i) || file.calls.has(event.id) ? [i] : []);
  const all = events.map((_, i) => i);
  const rowsShown = () => page.locator("#events .event:not([hidden]) .row-button").evaluateAll(
    buttons => buttons.map(button => Number(button.dataset.index))
  );
  async function checkRows(expected) {
    assert.deepEqual(await rowsShown(), expected);
    assert.equal(await page.locator("#count").textContent(), expected.length + " of " + events.length + " events");
  }
  const listed = () => page.locator("#files .file:not([hidden]) .file-pick").evaluateAll(picks => picks.map(pick => pick.title));
  const row = file => page.locator(`#files .file-pick[title="${file.path}"]`);
  const chip = page.locator("#file-chip");
  const hash = () => page.evaluate(() => location.hash);
  const fileHash = file => "file=" + encodeURIComponent(shown(file.path));

  // Every written file is listed exactly once, earliest first.
  const titles = await listed();
  assert.equal(titles.length, files.size);
  assert.deepEqual(titles, [...files.keys()]);
  assert.equal(await page.locator("#files-count").textContent(), String(files.size));
  await checkRows(all);

  // Choosing a file filters the events to its writes and the calls that made them.
  const busiest = [...files.values()].sort((a, b) => b.writes.length - a.writes.length)[0];
  assert.ok(busiest.writes.length >= 5);
  await row(busiest).click();
  await checkRows(fileEvents(busiest));
  assert.equal(await row(busiest).getAttribute("aria-pressed"), "true");
  assert.equal(await chip.isVisible(), true);
  assert.equal(await page.locator("#file-chip-name").textContent(), shown(busiest.path));
  assert.equal(await hash(), "#" + fileHash(busiest));

  // Expand all opens each change to that file once, in order.
  await page.locator("#expand-diffs").click();
  const opened = await page.locator('#events .event:not([hidden]) .row-button[aria-expanded="true"]').evaluateAll(
    buttons => buttons.map(button => Number(button.dataset.index))
  );
  assert.deepEqual(opened, busiest.writes);
  await page.waitForFunction(count => document.querySelectorAll("#events .event:not([hidden]) .event-diff[open] .diff-view").length === count,
    busiest.writes.length);
  await page.locator("#collapse-diffs").click();

  // The chip, the row itself, and Escape each clear it.
  await page.locator("#file-chip-clear").click();
  await checkRows(all);
  assert.equal(await chip.isVisible(), false);
  assert.equal(await hash(), "");
  await row(busiest).click();
  await checkRows(fileEvents(busiest));
  await row(busiest).click();
  await checkRows(all);
  await row(busiest).click();
  await page.keyboard.press("Escape");
  await checkRows(all);

  // File, range and kind combine; the panel follows the range.
  const chart = page.locator("#chart");
  async function point(ms) {
    const box = await chart.boundingBox();
    return {x: box.x + 76 + ms / header.duration_ms * (box.width - 88), y: box.y + 107};
  }
  const spread = [...files.values()].find(file => file.writes.length >= 3 &&
    events[file.writes.at(-1)].offset_ms - events[file.writes[0]].offset_ms > header.duration_ms / 2);
  assert.ok(spread, "fixture has a file written early and late");
  await row(spread).click();
  const a = await point(0), b = await point(header.duration_ms / 2);
  await page.mouse.move(a.x + 2, a.y);
  await page.mouse.down();
  await page.mouse.move(b.x, b.y, {steps: 8});
  await page.mouse.up();
  const [start, end] = /range=(\d+)-(\d+)/.exec(await hash()).slice(1).map(Number);
  assert.match(await hash(), new RegExp("^#range=\\d+-\\d+&" + fileHash(spread).replace(/[.]/g, "\\.") + "$"));
  const inRange = i => events[i].offset_ms != null && events[i].offset_ms <= end &&
    events[i].offset_ms + (events[i].call?.duration_ms ?? 0) >= start;
  await page.locator("#kind-filter").selectOption("write");
  const combined = fileEvents(spread).filter(i => inRange(i) && events[i].kind === "write");
  assert.ok(combined.length > 0 && combined.length < spread.writes.length);
  await checkRows(combined);
  const touched = [...files.values()].filter(file => file.writes.some(inRange));
  assert.ok(touched.length < files.size);
  assert.equal(await page.locator("#files-count").textContent(), touched.length + " of " + files.size + " in range");
  assert.deepEqual(new Set(await listed()), new Set(touched.map(file => file.path)));
  assert.equal(await row(spread).locator(".file-writes").textContent(), "×" + spread.writes.filter(inRange).length);

  // The view survives a reload; bad values are ignored.
  const kept = await hash();
  await page.reload();
  assert.equal(await hash(), kept);
  await checkRows(fileEvents(spread).filter(inRange));
  assert.equal(await page.locator("#file-chip-name").textContent(), shown(spread.path));
  for (const bad of ["#file=nope", "#file=%E0%A4%A&range=bad", "#range=5-1&file="]) {
    await page.goto(url + bad);
    await page.reload();
    await checkRows(all);
    assert.equal(await chip.isVisible(), false);
  }

  // A tick names its time on hover and jumps to its write.
  await page.goto(url);
  const target = [...files.values()].find(file => file.writes.length === 1 && events[file.writes[0]].write.certainty === "recorded");
  const tick = row(target).locator("xpath=../div[contains(@class, 'file-strip')]/span[contains(@class, 'tick')]");
  const box = await tick.boundingBox();
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  const write = events[target.writes[0]];
  const elapsed = await page.locator(`#events .row-button[data-index="${target.writes[0]}"] .row-times .mono`).textContent();
  assert.match(await page.locator("#file-tip").textContent(), new RegExp("^Write 1 of 1 · \\+\\d+ −\\d+\\n" + elapsed.replace(".", "\\.") + " · \\d+:\\d\\d:\\d\\d [AP]M EDT$"));
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
  const current = page.locator("#events .event.current .row-button");
  assert.equal(await current.getAttribute("data-index"), String(target.writes[0]));
  assert.equal(await current.getAttribute("aria-expanded"), "true");
  assert.equal(write.kind, "write");

  // The path filter and each sort.
  await page.locator("#files-filter").fill("workers/");
  const workers = [...files.keys()].filter(path => shown(path).includes("workers/"));
  assert.ok(workers.length > 1);
  assert.deepEqual(await listed(), workers);
  assert.equal(await page.locator("#files-count").textContent(), workers.length + " of " + files.size);
  await page.locator("#files-filter").fill("");
  const first = file => events[file.writes[0]].offset_ms;
  await page.locator("#files-sort").selectOption("most");
  assert.deepEqual(await listed(), [...files.values()].sort((a, b) =>
    b.lines - a.lines || b.writes.length - a.writes.length || first(a) - first(b)).map(file => file.path));
  await page.locator("#files-sort").selectOption("path");
  const grouped = await page.locator("#files .file-list > li:not([hidden])").evaluateAll(items => items.map(item =>
    item.classList.contains("file-group") ? {group: item.firstChild.textContent} : {path: item.firstChild.title}));
  const seen = new Set();
  let folder;
  for (const item of grouped) {
    if (item.group) {
      assert.ok(!seen.has(item.group), "each folder appears once");
      seen.add(folder = item.group);
    } else {
      const display = shown(item.path);
      assert.equal(display.slice(0, display.lastIndexOf("/") + 1) || "./", folder);
    }
  }
  assert.equal(grouped.filter(item => item.path).length, files.size);
  assert.equal(grouped.at(-1).path.startsWith("/"), true, "paths outside the working directory come last");
  await page.locator("#files-sort").selectOption("first");
  assert.deepEqual(await listed(), [...files.keys()]);

  // Rows are buttons: arrows move between them and Enter chooses.
  await page.locator("#files .file-pick").first().focus();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ArrowDown");
  const third = [...files.values()][2];
  assert.equal(await page.evaluate(() => document.activeElement.title), third.path);
  await page.keyboard.press("Enter");
  await checkRows(fileEvents(third));
  await page.keyboard.press("Escape");
  await checkRows(all);

  // Narrow: the Files button opens the panel, choosing a file closes it.
  await page.setViewportSize({width: 390, height: 844});
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 390);
  await page.locator("#files-toggle").click();
  assert.equal(await page.locator("#files-panel").isVisible(), true);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 390);
  await row(busiest).click();
  assert.equal(await page.locator("#files-panel").isVisible(), false);
  assert.equal(await chip.isVisible(), true);
  await checkRows(fileEvents(busiest));
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 390);
  assert.deepEqual(errors, []);
  await page.close();
}

async function main() {
  const started = Date.now();
  const [url, longURL] = process.argv.slice(2).map(file => pathToFileURL(resolve(file)).href);
  const browser = await chromium.launch({executablePath: process.env.CHROME_BIN || "/usr/bin/google-chrome"});
  try {
    await test(browser, url);
    if (longURL) await testFiles(browser, longURL);
    console.log("Browser test passed in " + ((Date.now() - started) / 1000).toFixed(1) + " s");
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
