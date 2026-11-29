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
    const gutter = await chart.evaluate(el => el.classList.contains("with-context") ? 88 : 76);
    return {x: box.x + gutter + ms / header.duration_ms * (box.width - gutter - 12), y: box.y + box.height - 6};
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
  const all = events.flatMap((event, i) => event.kind === "usage" ? [] : [i]);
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
  assert.match(summary, /\$[\d.]+ of \$[\d.]+, \d+%/);
  const expectedRangeCost = events.filter(e => e.cost && e.offset_ms >= start && e.offset_ms <= end)
    .reduce((sum, e) => sum + e.cost.total, 0);
  assert.ok(expectedRangeCost > 0 && expectedRangeCost < header.cost.total);
  assert.ok(summary.endsWith(", " + Math.round(expectedRangeCost / header.cost.total * 100) + "%"));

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
  // The folded usage does not add another stop for the keyboard cursor.
  await page.keyboard.press("ArrowRight");
  const last = page.locator("#events .event.current .row-button");
  assert.equal(await last.getAttribute("data-index"), String(all.at(-1)));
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
  const all = events.flatMap((event, i) => event.kind === "usage" ? [] : [i]);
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
  assert.match(await page.locator("#file-cost").textContent(), /^· \$[\d.]+$/);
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
    const gutter = await chart.evaluate(el => el.classList.contains("with-context") ? 88 : 76);
    return {x: box.x + gutter + ms / header.duration_ms * (box.width - gutter - 12), y: box.y + box.height - 6};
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
  await tick.hover();
  const write = events[target.writes[0]];
  const elapsed = await page.locator(`#events .row-button[data-index="${target.writes[0]}"] .row-times .mono`).textContent();
  assert.match(await page.locator("#file-tip").textContent(), new RegExp("^Write 1 of 1 · \\+\\d+ −\\d+\\n" + elapsed.replace(".", "\\.") + " · \\d+:\\d\\d:\\d\\d [AP]M EDT$"));
  await tick.click();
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

async function testFidelity(browser, url) {
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.addInitScript(() => {
    const fillText = CanvasRenderingContext2D.prototype.fillText;
    CanvasRenderingContext2D.prototype.fillText = function (text, ...args) {
      if (this.canvas.id === "chart") {
        if (text === "Context size") window.contextLabels = [text];
        if (text.startsWith("Peak ")) window.contextLabels.push(text);
      }
      return fillText.call(this, text, ...args);
    };
  });
  await page.goto(url);
  const key = page.locator("#key");
  assert.equal(await key.getAttribute("open"), null);
  assert.match(await page.locator("#run-settings").textContent(), /claude-example.*default.*topic\/export.*2\.10\.0/);
  await key.locator("summary").click();
  assert.equal(await key.getByText("Hollow ticks").isVisible(), true);
  await key.locator("summary").click();
  assert.equal(await page.locator(".row-button .stop-mark").textContent(), "Hit the output limit");
  const usageRows = page.locator("#events .event:not([hidden]) .kind:text-is('Token usage')");
  assert.equal(await usageRows.count(), 0);
  const filter = page.locator("#kind-filter");
  await filter.selectOption({label: "Token rows"});
  assert.equal(await usageRows.count(), 2);
  await filter.selectOption("");
  assert.equal(await usageRows.count(), 0);
  const output = page.getByRole("button", {name: /Read 75k tokens \(23k from cache\), wrote 637/});
  await output.click();
  assert.equal(await page.getByText("50,000 input tokens saved to cache", {exact: false}).isVisible(), true);
  const context = page.getByRole("button", {name: /7 context additions: tool list change, 2 reminders/});
  await context.click();
  await page.getByText("Available tools: Read, Bash, Write. Removed: LegacyLookup.", {exact: true}).waitFor({state: "visible"});
  await page.getByText("A new model-visible addition.", {exact: true}).waitFor({state: "visible"});

  await page.locator("#chart").scrollIntoViewIfNeeded();
  const canvas = await page.locator("#chart").boundingBox();
  await page.waitForFunction(() => window.contextLabels?.includes("Peak 75.2k"));
  const at = ms => canvas.x + 88 + ms / 21000 * (canvas.width - 100);
  await page.mouse.move(at(14500), canvas.y + 83);
  assert.match(await page.locator("#chart").getAttribute("title"), /Context size · 75,000 tokens.*0:14.5/);
  await page.mouse.move(at(10000), canvas.y + 83);
  await page.mouse.down();
  await page.mouse.move(at(18000), canvas.y + 83, {steps: 6});
  await page.mouse.up();
  await page.waitForFunction(() => window.contextLabels?.includes("Peak 75k"));
  await page.locator("#zoom-selection").click();
  assert.match(await page.evaluate(() => location.hash), /^#range=/);
  const file = page.locator("#files .file-pick").filter({hasText: "notes.md"});
  await file.click();
  assert.equal(await page.locator("#file-chip-name").textContent(), "notes.md");
  await page.locator("#expand-diffs").click();
  const diff = page.locator("#events .event:not([hidden]) .diff-view");
  assert.equal(await diff.locator(".diff-line.add code").textContent(), "+fresh example");
  assert.equal(await diff.locator(".diff-line.remove code").textContent(), "-old example");
  assert.equal(await page.locator("#events .event:not([hidden]) .summary").filter({hasText: "1 more file changed than was recorded"}).count(), 1);
  assert.deepEqual(errors, []);
  await page.close();
}

async function testCost(browser, url, unknownURL) {
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.goto(url);
  const {header, events} = JSON.parse(await page.locator("#trace-data").textContent());
  const chart = page.locator("#chart");
  assert.match(await chart.getAttribute("aria-label"), /Cost lane/);
  const biggest = events.reduce((best, e, index) => e.cost?.total > (events[best]?.cost?.total ?? -1) ? index : best, -1);
  const at = events[biggest].offset_ms;
  assert.ok(at > 0 && at < header.duration_ms);
  const box = await chart.boundingBox();
  const gutter = await chart.evaluate(el => el.classList.contains("with-context") ? 88 : 76);
  const x = ms => box.x + gutter + ms / header.duration_ms * (box.width - gutter - 12);
  const laneY = box.y + box.height - 25;
  // The real canvas has a colored stack above the baseline at the priciest response.
  const pixel = await chart.evaluate((el, {x, y}) => [...el.getContext("2d").getImageData(
    Math.round(x * devicePixelRatio), Math.round(y * devicePixelRatio), 1, 1
  ).data], {x: x(at) - box.x, y: laneY - box.y});
  assert.ok(pixel[3] > 0 && Math.max(...pixel.slice(0, 3)) - Math.min(...pixel.slice(0, 3)) > 35, pixel.join(","));
  await page.mouse.move(x(at), laneY);
  assert.match(await chart.getAttribute("title"), /Cost.*\$.*\nFresh input.*\nCache read.*\nCache write.*\nOutput.*\nRunning total/s);
  await page.mouse.move(x(at * 0.8), laneY);
  await page.mouse.down();
  await page.mouse.move(x(at + (header.duration_ms - at) / 4), laneY, {steps: 8});
  await page.mouse.up();
  assert.match(await page.locator("#range-summary").textContent(), /\$[\d.]+ of \$[\d.]+/);
  const [from, to] = (await page.evaluate(() => location.hash)).slice("#range=".length).split("-").map(Number);
  await page.locator("#zoom-selection").click();
  const zoomedX = box.x + gutter + (at - from) / (to - from) * (box.width - gutter - 12);
  await page.mouse.move(zoomedX, laneY);
  assert.match(await chart.getAttribute("title"), /Running total/);
  await page.locator("#clear-range").click();
  await page.locator("#cost-order").click();
  const first = page.locator("#events .event:not([hidden]) .row-button").first();
  assert.equal(await first.getAttribute("data-index"), String(biggest));
  await first.click();
  assert.match(await first.locator("xpath=..").textContent(), /Cost breakdown.*Fresh input.*Cache read.*Cache write.*Output/s);

  await page.locator("#where-cost > summary").click();
  const top = page.locator("#where-cost [data-event]").first();
  const topId = await top.getAttribute("data-event");
  const expectedTop = events.filter(e => e.carried_cost?.estimated_cost != null)
    .sort((a, b) => b.carried_cost.estimated_cost - a.carried_cost.estimated_cost)[0];
  assert.equal(topId, expectedTop.id);
  await top.click();
  const current = page.locator("#events .event.current");
  assert.equal(await current.locator(".row-button").getAttribute("data-index"), String(events.indexOf(expectedTop)));
  assert.match(await current.locator(".body").textContent(), /Estimated carried cost.*Added about.*re-read.*about \$/s);

  if (unknownURL) {
    await page.goto(unknownURL);
    assert.match(await page.locator("#cost-status").textContent(), /no price for codex-example/);
    assert.equal(await page.locator("#cost-order, #chart.with-cost, .row-cost").count(), 0);
    assert.doesNotMatch(await page.locator("#facts").textContent(), /Estimated cost|\$/);
  }
  assert.deepEqual(errors, []);
  await page.close();
}

async function main() {
  const started = Date.now();
  const [url, longURL, fidelityURL, unknownURL] = process.argv.slice(2).map(file => pathToFileURL(resolve(file)).href);
  const browser = await chromium.launch({executablePath: process.env.CHROME_BIN || "/usr/bin/google-chrome"});
  try {
    await test(browser, url);
    if (longURL) await testFiles(browser, longURL);
    if (fidelityURL) await testFidelity(browser, fidelityURL);
    await testCost(browser, longURL ?? url, unknownURL);
    console.log("Browser test passed in " + ((Date.now() - started) / 1000).toFixed(1) + " s");
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
