const assert = require("node:assert/strict");
const {execFileSync, spawn} = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const {join, resolve} = require("node:path");
const {pathToFileURL} = require("node:url");
const {chromium} = require("playwright");

// Choose exactly these kind chips; none shows every kind except token rows.
async function chooseKinds(page, ...kinds) {
  for (const chip of await page.locator("#kind-chips .chip").all()) {
    const want = kinds.includes(await chip.getAttribute("data-kind"));
    if ((await chip.getAttribute("aria-pressed") === "true") !== want) await chip.click();
  }
}

// The first animation frame sets the scale and paints the canvas.
async function waitForChart(page) {
  await page.waitForFunction(() => {
    const canvas = document.querySelector("#chart");
    return canvas.width === Math.round(canvas.clientWidth * devicePixelRatio) &&
      canvas.height === Math.round(canvas.clientHeight * devicePixelRatio);
  });
}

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
  await waitForChart(page);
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

  await chooseKinds(page, "tool");
  await checkRows(selected.filter(i => events[i].kind === "tool"));
  const query = "./internal/store -count=1";
  const searched = selected.filter(i => events[i].call?.input.includes(query));
  assert.equal(searched.length, 1);
  await page.locator("#search").fill(query);
  await page.waitForFunction(count => document.querySelector("#count").textContent === count,
    searched.length + " of " + events.length + " events");
  await checkRows(searched);
  await page.locator("#search").fill("");
  await chooseKinds(page, "write");
  await checkRows(selected.filter(i => events[i].kind === "write"));
  // Several kinds at once.
  await chooseKinds(page, "write", "tool");
  await checkRows(selected.filter(i => events[i].kind === "write" || events[i].kind === "tool"));
  await chooseKinds(page);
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
  // The readout's time, without the cost that follows it on a priced trace.
  cursor.textContent = () => cursor.evaluate(el => el.firstChild?.textContent ?? "");
  const previous = await cursor.textContent();
  await page.mouse.click(at.x, at.y);
  assert.notEqual(await cursor.textContent(), previous);
  assert.equal(await cursor.textContent(), "at 6:18.0");
  const row = page.locator('[data-index="' + target + '"]');
  const rowElapsed = await row.locator(".c-elapsed").textContent();
  assert.equal(await cursor.textContent(), "at " + rowElapsed);
  assert.equal(await row.getAttribute("aria-expanded"), "true");
  const rowTop = (await row.boundingBox()).y;
  const column = await page.locator(".column-head").boundingBox();
  assert.ok(Math.abs(rowTop - column.y - column.height) <= 2, "jump aligns the row beneath the column header");

  await page.keyboard.press("Shift+ArrowRight");
  assert.match(await addressRange(), /^#range=/);
  const nextElapsed = await page.locator("#events .event.current .c-elapsed").textContent();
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

// The events table: columns, sorting, the outline, filters, an opened command, a picture, and notes in folded groups.
async function testTable(browser, recap) {
  const dir = fs.mkdtempSync(join(os.tmpdir(), "recap-table-"));
  const notesFile = join(dir, "notes.json");
  const html = join(dir, "trace.html");
  const trace = JSON.parse(execFileSync(recap, ["trace", demo, "--format", "json"]));
  // The thinking of a response with several parts, which the page groups under a response row.
  const inGroup = trace.events.find(e => e.kind === "thinking" && e.response_event &&
    trace.events.filter(o => o.response_event === e.response_event && ["thinking", "output", "tool"].includes(o.kind)).length > 2);
  execFileSync(recap, ["note", "add", demo, "--notes", notesFile, "--event", inGroup.id, "Inside a response group"]);
  execFileSync(recap, ["trace", demo, "--notes", notesFile, ...clockFlags, "--out", html]);
  const url = pathToFileURL(html).href;
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = watch(page);
  await page.goto(url);
  const {events, header} = JSON.parse(await page.locator("#trace-data").textContent());
  const shownRows = () => page.locator("#events .event:not([hidden]) > .row-button").evaluateAll(buttons => buttons.map(b => Number(b.dataset.index)));
  const timeOrder = await shownRows();
  const summaryWidth = () => page.locator("#column-head .c-summary").evaluate(head => head.getBoundingClientRect().width);
  const initialSummaryWidth = await summaryWidth();
  assert.equal(await page.locator("#files-panel").isVisible(), true);
  assert.ok(initialSummaryWidth >= 320, "Summary with Files open: " + initialSummaryWidth + "px");
  const clippedHeads = await page.locator("#column-head [role='columnheader']").evaluateAll(heads => heads.filter(head => {
    const label = head.querySelector("button[data-sort]") ?? head;
    return getComputedStyle(label).whiteSpace !== "nowrap" || label.scrollWidth > label.clientWidth;
  }).map(head => head.textContent));
  assert.deepEqual(clippedHeads, [], "column heads fit on one line");

  const costDecimals = () => page.locator("#events .row-cost:visible").evaluateAll(cells => cells
    .filter(cell => getComputedStyle(cell).visibility === "visible")
    .map(cell => /^(?:under )?\$\d+\.(\d+)$/.exec(cell.textContent)?.[1].length ?? 0));
  const decimals = await costDecimals();
  assert.ok(decimals.length > 1 && decimals[0] >= 2 && decimals.every(n => n === decimals[0]), "visible costs use the same number of decimals");

  // One line per row: at least 16 rows show as the page opens, and 25 with the timeline pinned.
  const fullRows = () => page.evaluate(() => {
    const top = Math.max(0, document.querySelector("#column-head").getBoundingClientRect().bottom);
    return [...document.querySelectorAll("#events > :not([hidden])")].filter(row => {
      const box = row.getBoundingClientRect();
      return box.top >= top - 1 && box.bottom <= innerHeight + 1;
    }).length;
  });
  const rowHeight = await page.locator("#events .event:not([hidden]) > .row-button").first().evaluate(b => b.getBoundingClientRect().height);
  assert.ok(rowHeight <= 28, "a row is " + rowHeight + "px");
  assert.ok(await fullRows() >= 16, "rows at open: " + await fullRows());
  assert.ok(await page.locator("#chart").evaluate(c => c.getBoundingClientRect().top) <= 220, "the timeline starts within 220px");
  await page.evaluate(() => window.scrollTo(0, document.querySelector("#pinned").getBoundingClientRect().top + scrollY + 1));
  assert.ok(await fullRows() >= 25, "rows with the timeline pinned: " + await fullRows());
  await page.evaluate(() => window.scrollTo(0, 0));

  // Claude Code's own cost record shows beside the estimate and never as a row.
  assert.match(await page.locator("#facts").textContent(), /Claude Code reported \$0\.37, recap estimates \$0\.\d+/);
  assert.equal(await page.locator("#events", {hasText: "Unrecognized"}).count(), 0);

  // Sort by a column, then back to time order.
  await page.locator("#column-head button[data-sort='duration']").click();
  const longest = await shownRows();
  const durations = longest.map(i => events[i].call?.duration_ms ?? (events[i].kind === "thinking" ? events[i].thinking_duration_ms ?? events[i].wait_ms : events[i].wait_ms) ?? -1);
  assert.ok(durations.every((d, i) => i === 0 || durations[i - 1] >= d), "longest first");
  assert.equal(await page.locator("#sort-chip-name").textContent(), "Sorted by Duration, longest first");
  assert.equal(await page.locator(".group-row:not([hidden])").count(), 0, "a sorted table is flat");
  await page.locator("#column-head button[data-sort='duration']").click();
  assert.equal(await page.locator("#sort-chip-name").textContent(), "Sorted by Duration, shortest first");
  await page.locator("#sort-clear").click();
  assert.deepEqual(await shownRows(), timeOrder);
  assert.equal(await page.locator("#sort-chip").isVisible(), false);
  await page.locator("#column-head button[data-sort='files']").click();
  await page.locator("#column-head button[data-sort='time']").first().click();
  assert.deepEqual(await shownRows(), timeOrder);

  // The outline: a response row holds its parts; Fold to responses leaves the steps.
  const group = page.locator(".group-row:not([hidden])").first();
  assert.equal(await group.locator(".kind").textContent(), "Response");
  assert.match(await group.locator(".fold-count").textContent(), /^\d+ parts$/);
  await page.locator("#fold-all").click();
  const folded = await shownRows();
  assert.ok(folded.length < timeOrder.length);
  assert.ok(folded.every(i => events[i].kind !== "write" && !events[i].commit), "writes and commits fold under their calls");
  assert.equal(await page.locator(".group-row:not([hidden])").count(), await page.locator(".group-row").count());
  assert.match(await page.locator("#count").textContent(), new RegExp("^" + folded.length + " of "));
  // A folded response row still carries its duration, result and cost. This response changed no files.
  for (const column of ["duration", "result", "cost"]) assert.notEqual(await group.locator(".c-" + column).textContent(), "", column);
  assert.ok((await costDecimals()).every(n => n === decimals[0]), "folded costs keep the page's decimal places");
  await group.locator(".group-button").click();
  assert.ok((await shownRows()).length > folded.length, "clicking a response row unfolds it");
  await page.locator("#fold-all").click();
  await page.locator("#fold-all").click();
  assert.deepEqual(await shownRows(), timeOrder);

  // The keyboard: Down moves, Left folds, Right unfolds, Enter opens.
  const groupButton = group.locator(".group-button");
  await groupButton.focus();
  await page.keyboard.press("ArrowLeft");
  assert.equal(await groupButton.getAttribute("aria-expanded"), "false");
  await page.keyboard.press("ArrowRight");
  assert.equal(await groupButton.getAttribute("aria-expanded"), "true");
  await page.keyboard.press("ArrowDown");
  const focused = await page.evaluate(() => Number(document.activeElement.dataset.index));
  assert.ok(Number.isInteger(focused) && events[focused].response_event, "Down moves into the group");
  await page.keyboard.press("Enter");
  assert.equal(await page.locator(`#events .row-button[data-index="${focused}"]`).getAttribute("aria-expanded"), "true");
  await page.keyboard.press("Enter");

  // Hide a column; the choice survives a reload, as does the row height.
  await page.locator("#columns-button").click();
  await page.locator("#columns-menu input[data-column='tool']").uncheck();
  await page.locator("#columns-menu [data-density='comfortable']").click();
  await page.keyboard.press("Escape");
  assert.equal(await page.locator("#column-head .c-tool").isVisible(), false);
  assert.equal(await page.locator("#events .event:not([hidden]) .c-tool").first().isVisible(), false);
  assert.ok(await summaryWidth() > initialSummaryWidth, "hiding Tool gives its width to Summary");
  await page.reload();
  assert.equal(await page.locator("#column-head .c-tool").isVisible(), false);
  assert.ok(await page.locator("#events .event:not([hidden]) > .row-button").first().evaluate(b => b.getBoundingClientRect().height) > rowHeight);
  await page.locator("#columns-button").click();
  await page.locator("#columns-menu input[data-column='tool']").check();
  await page.locator("#columns-menu [data-density='compact']").click();
  await page.keyboard.press("Escape");
  assert.equal(await page.locator("#column-head .c-tool").isVisible(), true);

  // Failed only, then with Slower than and a kind.
  const failed = events.flatMap((e, i) => e.call?.status === "failed" ? [i] : []);
  await page.locator("#failed-only").click();
  assert.deepEqual(await shownRows(), failed);
  assert.ok((await page.locator("#events .event:not([hidden]) .c-result").allTextContents()).every(text => /^(failed|exit \d+)$/.test(text)));
  await page.locator("#slower-than").selectOption("5000");
  assert.deepEqual(await shownRows(), failed.filter(i => events[i].call.duration_ms >= 5000));
  await page.locator("#failed-only").click();
  await page.locator("#slower-than").selectOption("");
  assert.deepEqual(await shownRows(), timeOrder);

  // Cache rebuilds only: the one response whose cache was rebuilt after the end-to-end run.
  const rebuilt = events.flatMap((e, i) => e.cache_rebuild ? [i] : []);
  assert.equal(rebuilt.length, 1);
  assert.equal(header.cache_rebuilds.after_pause.count, 1);
  assert.match(await page.locator("#facts").textContent(), /Cache rebuilds1 after pause/);
  const rebuildsOnly = page.locator("#rebuilds-only");
  assert.equal(await rebuildsOnly.isVisible(), true);
  await rebuildsOnly.click();
  assert.deepEqual(await shownRows(), rebuilt);
  assert.equal(await page.locator("#events .event:not([hidden]) .rebuild-mark").first().textContent(), "Cache rebuilt");
  const rebuildRow = page.locator(`#events .row-button[data-index="${rebuilt[0]}"]`).locator("..");
  await rebuildRow.locator(".row-button").click();
  const sentence = await rebuildRow.locator(".rebuild-sentence").textContent();
  assert.ok(sentence.startsWith("Cache rebuilt after 6 min 54 s, longer than its 5 min lifetime, waiting on a command (npm run test:e2e, 6 min 48 s). " +
    "13,315 tokens were sent again at the write price: about $0.046 more than a cache read."), sentence);
  await rebuildRow.locator(".row-button").click();
  await rebuildsOnly.click();
  assert.deepEqual(await shownRows(), timeOrder);

  // A command opens with its command and output at once; ids wait under Source record.
  const command = timeOrder.find(i => events[i].call?.status === "failed" && events[i].call.output);
  const commandRow = page.locator(`#events .row-button[data-index="${command}"]`).locator("..");
  await commandRow.locator(".row-button").click();
  assert.equal(await commandRow.locator(".body pre").first().textContent(), events[command].call.command);
  assert.equal(await commandRow.getByText(events[command].call.output.split("\n")[0], {exact: false}).first().isVisible(), true);
  assert.match(await commandRow.locator(".body").textContent(), /Output · (exit \d+|Failed)/);
  assert.equal(await commandRow.locator(".source-record").getAttribute("open"), null);
  assert.equal(await commandRow.getByText(events[command].record_type, {exact: true}).isVisible(), false);
  await commandRow.locator(".row-button").click();

  // A picture: the Read row names it, the opened row shows it, and no base64 shows as text.
  const read = events.findIndex(e => e.images?.length);
  const readRow = page.locator(`#events .row-button[data-index="${read}"]`).locator("..");
  assert.match(await readRow.locator(".summary").textContent(), /field-notes-empty\.png · picture 2560x1600/);
  await readRow.locator(".row-button").click();
  const img = readRow.locator(".picture img");
  await img.waitFor({state: "visible"});
  assert.equal(await img.evaluate(el => el.decode().then(() => el.naturalWidth)), 2000, "the picture decodes");
  assert.match(await readRow.locator("figcaption").textContent(), /Picture 2560×1600, shown to the model at 2000×1250 · image\/png/);
  assert.doesNotMatch(await readRow.textContent(), /iVBORw0KGgo/);
  assert.equal(await page.locator("#events .kind.input", {hasText: "Input"}).filter({has: page.locator("xpath=..//*[contains(text(), '[Image:')]")}).count(), 0);

  // A note inside a folded response: jumping to it from the Notes tab unfolds the group.
  await page.locator("#fold-all").click();
  const noted = events.findIndex(e => e.id === inGroup.id);
  assert.equal(await page.locator(`#events .row-button[data-index="${noted}"]`).isVisible(), false);
  await page.locator("#notes-tab").click();
  await page.locator("#notes-view .note-item", {hasText: "Inside a response group"}).click();
  assert.equal(await page.locator(`#events .row-button[data-index="${noted}"]`).isVisible(), true);
  assert.equal(await page.locator(".note-card", {hasText: "Inside a response group"}).isVisible(), true);

  // On a phone the controls scroll above the timeline, and Filters brings them back.
  await page.setViewportSize({width: 390, height: 844});
  await page.reload();
  await page.evaluate(() => window.scrollBy(0, document.querySelector("#events").getBoundingClientRect().top + 150));
  const [timelineBox, headBox, searchBox] = await Promise.all(["#timeline", "#column-head", "#search"].map(id => page.locator(id).boundingBox()));
  assert.ok(Math.abs(timelineBox.y) <= 1, "the timeline stays pinned");
  assert.ok(Math.abs(headBox.y - timelineBox.y - timelineBox.height) <= 1, "the column head stays below the timeline");
  assert.ok(searchBox.y + searchBox.height <= 0, "the search box scrolls off screen");
  const phoneRows = await fullRows();
  assert.ok(phoneRows >= 12, "fully visible rows on a phone: " + phoneRows);
  await page.getByRole("button", {name: "Filters", exact: true}).click();
  const returnedSearch = await page.locator("#search").boundingBox();
  assert.ok(returnedSearch.y >= timelineBox.height && returnedSearch.y + returnedSearch.height <= 844, "Filters brings search back");
  assert.deepEqual(errors, []);
  await page.close();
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
    if (!event.write?.path) return;
    if (!files.has(event.write.path)) files.set(event.write.path, {scope: event.write.scope, path: event.write.path, writes: [], calls: new Set(), lines: 0});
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

  // Every written file is listed exactly once, with project files first and scratch closed.
  const scratch = page.locator(".scratch-files");
  const scratchFiles = [...files.values()].filter(file => file.scope === "scratch");
  const scopeOrder = file => ({project: 0, outside: 1, scratch: 2})[file.scope];
  assert.ok(scratchFiles.length > 0);
  assert.equal(await scratch.getAttribute("open"), null);
  assert.equal(await scratch.locator("summary").textContent(), scratchFiles.length + " scratch file");
  assert.equal(await scratch.locator(".file-pick").first().isVisible(), false);
  const ordered = [...files.values()].sort((a, b) => scopeOrder(a) - scopeOrder(b));
  const titles = await listed();
  assert.equal(titles.length, files.size);
  assert.deepEqual(titles, ordered.map(file => file.path));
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
  await chooseKinds(page, "write");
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
  const elapsed = await page.locator(`#events .row-button[data-index="${target.writes[0]}"] .c-elapsed`).textContent();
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
    scopeOrder(a) - scopeOrder(b) || b.lines - a.lines || b.writes.length - a.writes.length || first(a) - first(b)).map(file => file.path));
  await page.locator("#files-sort").selectOption("path");
  const grouped = await page.locator("#files > .file-list > li:not([hidden])").evaluateAll(items => items.map(item =>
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
  assert.equal(grouped.filter(item => item.path).length, files.size - scratchFiles.length);
  assert.equal(await scratch.locator(".file-pick").count(), scratchFiles.length);
  await page.locator("#files-sort").selectOption("first");
  assert.deepEqual(await listed(), ordered.map(file => file.path));

  // Rows are buttons: arrows move between them and Enter chooses.
  await page.locator("#files .file-pick").first().focus();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ArrowDown");
  const third = ordered[2];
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


// Notes on the real served page: write, reload, edit, delete, and survive a note added from the command line.
const demo = resolve(__dirname, "../testdata/trace-demo.jsonl");
const clockFlags = ["--tz", "America/New_York", "--clock", "12"];

function watch(page) {
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("console", message => {
    if (message.type() === "error") errors.push(message.text());
  });
  return errors;
}

async function serve(recap, notesFile, transcript = demo) {
  const server = spawn(recap, ["trace", transcript, "--serve", "--notes", notesFile, ...clockFlags], {stdio: ["ignore", "pipe", "inherit"]});
  const url = await new Promise((done, fail) => {
    let out = "";
    server.stdout.on("data", chunk => {
      out += chunk;
      if (out.includes("\n")) done(out.split("\n")[0].trim());
    });
    server.on("exit", code => fail(new Error("recap trace --serve exited with " + code)));
  });
  return {server, url};
}

// The timeline's lanes from the top, checked for even gaps, the axis right under the last lane,
// and a canvas no taller than the lanes and the axis labels need.
async function checkLanes(page) {
  const {bands, bottom, height} = await page.evaluate(() => {
    const bands = lanes.map((kind, i) => [labels[kind], yStart + i * rowHeight - laneHeight / 2, yStart + i * rowHeight + laneHeight / 2]);
    if (hasContextSize) bands.push(["Context size", contextY - 7, contextY + 11]);
    if (hasCostLane) bands.push(["Cost", costTop, costTop + costLaneHeight]);
    if (noteLaneShown) bands.push(["Notes", noteLaneY() - laneHeight / 2, noteLaneY() + laneHeight / 2]);
    return {bands, bottom: chartBottom, height: document.querySelector("#chart").clientHeight};
  });
  const gaps = bands.slice(1).map((band, i) => band[1] - bands[i][2]);
  assert.ok(gaps.every(gap => gap > 0 && gap === gaps[0]), "even lane gaps " + gaps);
  assert.equal(bottom - bands.at(-1)[2], gaps[0] + 2, "the axis sits under the last lane");
  assert.ok(height - bottom <= 22, "canvas is " + (height - bottom) + "px taller than the axis");
  return bands.map(band => band[0]);
}

const savedNotes = file => JSON.parse(fs.readFileSync(file, "utf8")).notes;
const editorClosed = page => page.waitForFunction(() => !document.querySelector(".note-editor"));

async function testServedNotes(browser, recap) {
  const dir = fs.mkdtempSync(join(os.tmpdir(), "recap-notes-"));
  const notesFile = join(dir, "notes.json");
  const {server, url} = await serve(recap, notesFile);
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = watch(page);
  try {
    await page.goto(url);
    const {events, header, notes_api: api} = JSON.parse(await page.locator("#trace-data").textContent());
    assert.equal(api.revision, 0);
    assert.equal(await page.locator(".note-card").count(), 0);
    const rows = events.filter(e => e.kind !== "usage").length;
    assert.equal(await page.locator("#count").textContent(), rows + " of " + events.length + " events");
    assert.deepEqual(await checkLanes(page), ["Input", "Output", "Thinking", "Tool call", "Disk write", "Context size", "Cost"], "no notes, no Notes lane");

    // An event note through the row's Add note control. The text is the person's own, markup included.
    const failing = events.findIndex(e => e.call?.error && e.call.input.includes("go test ./..."));
    const hostile = "Fails before HTTP </script><img src=x onerror=\"window.pwned=1\">\nsecond line kept";
    await page.locator(`#events [data-index="${failing}"]`).hover();
    await page.locator("#events .note-add").click();
    await page.locator(".note-editor textarea").fill(hostile);
    await page.locator(".note-editor input").fill("first-run  #failure");
    await page.keyboard.press("Control+Enter");
    await editorClosed(page);
    assert.match(await page.locator("#note-toast").textContent(), /^Saved/);

    // A moment note at the cursor's time, through "Note this moment". Clicking the axis sets the cursor.
    const chart = page.locator("#chart");
    const box = await chart.boundingBox();
    const margin = await page.evaluate(() => margin);
    const x = ms => box.x + margin + ms / header.duration_ms * (box.width - margin - 12);
    await page.mouse.click(x(113000), box.y + await page.evaluate(() => chartBottom + 8));
    assert.equal(await page.locator("#chart-cursor").evaluate(el => el.firstChild.textContent), "at 1:53.0");
    await page.locator(".note-moment").click();
    await page.locator(".note-editor textarea").fill("The brief changes here");
    await page.locator(".note-save").click();
    await editorClosed(page);

    // A period note: select on the timeline, then N. Saving may have scrolled the page.
    Object.assign(box, await chart.boundingBox());
    await page.mouse.move(x(26000), box.y + 30);
    await page.mouse.down();
    await page.mouse.move(x(185000), box.y + 30, {steps: 8});
    await page.mouse.up();
    const [start, end] = /range=(\d+)-(\d+)/.exec(await page.evaluate(() => location.hash)).slice(1).map(Number);
    assert.equal(await page.locator("#note-period").isVisible(), true);
    await page.keyboard.press("n");
    assert.match(await page.locator(".note-editor-title").textContent(), /^New note on 0:26 to 3:05/);
    await page.keyboard.type("The fix lands in this stretch");
    await page.keyboard.press("Control+Enter");
    await editorClosed(page);

    let saved = savedNotes(notesFile);
    assert.equal(saved.length, 3);
    const [eventNote, momentNote, periodNote] = saved;
    assert.deepEqual(eventNote.anchor, {kind: "event", offset_ms: events[failing].offset_ms, source: events[failing].source, event_kind: "tool"});
    assert.equal(eventNote.text, hostile);
    assert.deepEqual(eventNote.tags, ["first-run", "failure"]);
    assert.deepEqual(momentNote.anchor, {kind: "moment", offset_ms: 113000});
    assert.deepEqual(periodNote.anchor, {kind: "period", offset_ms: start, end_ms: end});

    // After a reload all three show in the table, the Notes lane and the list.
    await page.goto(url);
    const block = page.locator(`#events [data-index="${failing}"]`).locator("xpath=../following-sibling::*[1]");
    assert.equal(await block.getAttribute("class"), "note-block");
    assert.equal(await block.locator(".note-text").textContent(), hostile);
    assert.equal(await page.locator("#events img").count(), 0);
    assert.equal(await page.evaluate(() => window.pwned), undefined);
    assert.equal(await page.locator("#events .note-row").count(), 2);
    assert.match(await page.locator("#events .note-row").nth(0).textContent(), /^0:26\.0.*NoteCovers0:26 to 3:05/);
    assert.match(await page.locator("#count").textContent(), / · 3 notes$/);
    assert.deepEqual(await checkLanes(page), ["Input", "Output", "Thinking", "Tool call", "Disk write", "Context size", "Cost", "Notes"]);
    // The marks are drawn on the next animation frame.
    await page.waitForFunction(() => noteHits.length === 3);
    assert.deepEqual(await page.evaluate(() => noteHits.map(hit => Boolean(hit.period))).then(hits => hits.sort()), [false, false, true]);
    await page.locator("#notes-tab").click();
    assert.equal(await page.locator("#notes-tab-count").textContent(), "3");
    assert.deepEqual(await page.locator("#notes-view .note-item-head .mono").allTextContents(), ["0:20.4", "0:26 to 3:05", "1:53.0"]);

    // Hovering a mark in the lane names the note; clicking it jumps there.
    Object.assign(box, await chart.boundingBox());
    const lane = box.y + await page.evaluate(() => noteLaneY());
    await page.mouse.move(x(113000), lane);
    assert.match(await page.locator(".note-tip").textContent(), /^The brief changes here\n1:53\.0 · /);
    await page.mouse.click(x(113000), lane);
    const momentCard = page.locator(`.note-card[data-note="${momentNote.id}"]`);
    assert.equal(await momentCard.evaluate(card => card === document.activeElement && card.classList.contains("note-flash")), true);

    // Edit one, delete another.
    await momentCard.getByRole("button", {name: "Edit"}).click();
    await page.locator(".note-editor textarea").fill("The brief changes here: keep insertion order");
    await page.keyboard.press("Control+Enter");
    await editorClosed(page);
    const periodCard = page.locator(`.note-card[data-note="${periodNote.id}"]`);
    await periodCard.getByRole("button", {name: "Delete"}).click();
    await periodCard.getByRole("button", {name: "Delete"}).click();
    await page.waitForFunction(id => !document.querySelector(`.note-card[data-note="${id}"]`), periodNote.id);
    saved = savedNotes(notesFile);
    assert.deepEqual(saved.map(note => note.id), [eventNote.id, momentNote.id]);
    assert.equal(saved[1].text, "The brief changes here: keep insertion order");

    // A note added from the command line while the page is open survives a save from the page.
    const cli = execFileSync(recap, ["note", "add", demo, "--notes", notesFile, "--at", "0:30", "--author", "Automated check", "From the command line"]).toString().trim();
    const output = events.findIndex(e => e.kind === "output" && e.offset_ms > 300000);
    await page.locator(`#events [data-index="${output}"]`).focus();
    await page.keyboard.press("n");
    await page.keyboard.type("Saved after the command line note");
    await page.keyboard.press("Control+Enter");
    await editorClosed(page);
    saved = savedNotes(notesFile);
    assert.equal(saved.length, 4);
    assert.ok(saved.some(note => note.id === cli) && saved.some(note => note.text === "Saved after the command line note"));
    assert.equal(await page.locator(`.note-card[data-note="${cli}"] .note-author`).textContent(), "Automated check");
    await page.locator("#notes-tab").click();
    await page.locator("#notes-view select[aria-label='Author']").selectOption("Automated check");
    assert.deepEqual(await page.locator("#notes-view li:not([hidden]) .note-item-text").allTextContents(), ["From the command line"]);
    await page.locator("#notes-view select[aria-label='Author']").selectOption("");

    // Keyboard: Esc on typed text asks first, then discards; an empty editor closes at once.
    const quiet = events.findIndex(e => e.kind === "thinking");
    await page.locator(`#events [data-index="${quiet}"]`).focus();
    await page.keyboard.press("n");
    await page.keyboard.type("Not yet");
    await page.keyboard.press("Escape");
    assert.match(await page.locator(".note-editor-message").textContent(), /^Discard what you wrote\?/);
    assert.equal(await page.locator(".note-editor textarea").inputValue(), "Not yet");
    await page.keyboard.press("Escape");
    await editorClosed(page);
    assert.equal(await page.locator(`#events [data-index="${quiet}"]`).evaluate(row => row === document.activeElement), true);
    await page.keyboard.press("n");
    await page.keyboard.press("Escape");
    await editorClosed(page);
    assert.equal(savedNotes(notesFile).length, 4);
    // The page saved on a stale revision, was refused once, took the new list and saved again.
    const conflict = "Failed to load resource: the server responded with a status of 409 (Conflict)";
    assert.equal(errors.filter(error => error === conflict).length, 1);
    errors.splice(errors.indexOf(conflict), 1);
    await testNoteFilters(page, events, header);
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
    server.kill();
  }
}

// Notes hide and show with the chosen file, the period, the kinds filter and search.
async function testNoteFilters(page, events, header) {
  await page.goto(page.url().split("#")[0]);
  const shown = () => page.locator("#events .note-card:visible").evaluateAll(cards => cards.map(card => card.querySelector(".note-text").textContent));
  const all = await shown();
  assert.equal(all.length, 4);
  await chooseKinds(page, "note");
  assert.deepEqual(await shown(), all);
  const rows = await page.locator("#events .event:not([hidden]) .row-button").count();
  assert.equal(rows, 2, "Notes shows only the events that carry notes");
  await chooseKinds(page, "tool");
  assert.deepEqual(await shown(), [all.find(text => text.startsWith("Fails before"))]);
  await chooseKinds(page);
  await page.locator("#search").fill("insertion order");
  await page.waitForFunction(() => / · 1 note$/.test(document.querySelector("#count").textContent));
  assert.deepEqual(await shown(), ["The brief changes here: keep insertion order"]);
  await page.locator("#search").fill("first-run");
  await page.waitForFunction(() => /^1 of .* · 1 note$/.test(document.querySelector("#count").textContent) &&
    document.querySelector("#events .note-block:not([hidden]) .note-text")?.textContent.startsWith("Fails before"));
  assert.deepEqual(await shown(), [all.find(text => text.startsWith("Fails before"))]);
  await page.locator("#search").fill("");
  await page.waitForFunction(() => / · 4 notes$/.test(document.querySelector("#count").textContent));
  await page.locator("#files .file-pick").first().click();
  assert.deepEqual(await shown(), []);
  await page.locator("#file-chip-clear").click();
  await page.goto(page.url().split("#")[0] + "#range=100000-200000");
  assert.deepEqual(await shown(), ["The brief changes here: keep insertion order"]);
  // Jumping from the list clears what hides the note.
  await page.locator("#notes-tab").click();
  await page.locator("#notes-view .note-item", {hasText: "From the command line"}).click();
  assert.equal(await page.evaluate(() => location.hash), "");
  assert.equal(await page.locator(".note-card", {hasText: "From the command line"}).isVisible(), true);
}

// A static file keeps notes in this browser, and its download imports into the notes file.
async function testStaticNotes(browser, recap) {
  const dir = fs.mkdtempSync(join(os.tmpdir(), "recap-static-notes-"));
  const notesFile = join(dir, "notes.json");
  const html = join(dir, "trace.html");
  execFileSync(recap, ["trace", demo, "--notes", notesFile, ...clockFlags, "--out", html]);
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = watch(page);
  await page.goto(pathToFileURL(html).href);
  const {events} = JSON.parse(await page.locator("#trace-data").textContent());
  await page.locator("#notes-tab").click();
  assert.match(await page.locator(".notes-local").textContent(), /^Notes here live in this browser only\. Run recap trace <session> --serve to save them to the notes file\.$/);
  const read = events.findIndex(e => e.call?.name === "Read");
  await page.locator(`#events [data-index="${read}"]`).focus();
  await page.keyboard.press("n");
  assert.equal(await page.locator(".note-editor-message").textContent(), "Saved in this browser only.");
  await page.keyboard.type("Reads the test first\nthen the code");
  await page.keyboard.press("Control+Enter");
  await editorClosed(page);
  await page.goto(pathToFileURL(html).href + "#range=60000-90000");
  await page.locator("#note-period").click();
  await page.keyboard.type("A quiet stretch");
  await page.keyboard.press("Control+Enter");
  await editorClosed(page);
  await page.goto(pathToFileURL(html).href);
  assert.deepEqual(await page.locator("#events .note-text").allTextContents(), ["Reads the test first\nthen the code", "A quiet stretch"]);
  assert.equal(await page.locator("#events .note-author").first().textContent(), "This browser");
  await page.locator("#notes-tab").click();
  const [download] = await Promise.all([page.waitForEvent("download"), page.locator("#notes-download").click()]);
  const file = join(dir, "download.json");
  await download.saveAs(file);
  const imported = execFileSync(recap, ["note", "import", demo, file, "--notes", notesFile]).toString();
  assert.equal(imported, "Imported 2 notes. Skipped 0 already saved.\n");
  const trace = JSON.parse(execFileSync(recap, ["trace", demo, "--notes", notesFile, "--format", "json"]));
  assert.deepEqual(trace.notes.map(note => [note.anchor.kind, note.event_id ?? null, note.text]), [
    ["event", events[read].id, "Reads the test first\nthen the code"], ["period", null, "A quiet stretch"]]);
  assert.ok(trace.notes.every(note => note.author.trim() && !note.orphaned));
  assert.deepEqual(errors, []);
  await page.close();
}

// Notes on the rows main's fidelity fixture adds: a folded "Context added" row, a queue row,
// and a response carrying its token line.
async function testJoinedNotes(browser, recap) {
  const fidelity = resolve(__dirname, "../testdata/trace-claude-fidelity.jsonl");
  const dir = fs.mkdtempSync(join(os.tmpdir(), "recap-joined-notes-"));
  const notesFile = join(dir, "notes.json");
  const html = join(dir, "trace.html");
  const trace = JSON.parse(execFileSync(recap, ["trace", fidelity, "--notes", notesFile, "--format", "json"]));
  const eventID = (line, kind) => trace.events.find(e => e.source.line === line && e.kind === kind).id;
  const ids = {
    folded: eventID(2, "context"), attachment: eventID(5, "context"), queue: eventID(16, "queue"),
    response: eventID(17, "output"), usage: eventID(22, "usage"), foldedUsage: eventID(15, "usage"),
  };
  const add = (id, text) => execFileSync(recap, ["note", "add", fidelity, "--notes", notesFile, "--event", id, text]);
  add(ids.folded, "On the folded row");
  add(ids.attachment, "On the attached file");
  add(ids.queue, "On the queue");
  add(ids.response, "On the response");
  add(ids.usage, "On a token row");
  execFileSync(recap, ["trace", fidelity, "--notes", notesFile, "--out", html]);
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = watch(page);
  await page.goto(pathToFileURL(html).href);
  const {events} = JSON.parse(await page.locator("#trace-data").textContent());
  const at = id => events.findIndex(e => e.id === id);
  const row = id => page.locator(`#events .event > [data-index="${at(id)}"]`).locator("..");
  const card = text => page.locator(".note-card", {hasText: text});
  assert.deepEqual(await checkLanes(page), ["Input", "Output", "Thinking", "Tool call", "Disk write", "Context size", "Notes"]);

  // Closed, the folded row keeps its own note under it and says it holds the inner one.
  const folded = row(ids.folded);
  assert.match(await folded.textContent(), /7 context additions.*Holds 1 note/);
  assert.equal(await folded.locator("xpath=following-sibling::*[1]").getAttribute("class"), "note-block");
  assert.equal(await card("On the folded row").isVisible(), true);
  assert.equal(await card("On the attached file").isVisible(), false);
  assert.match(await page.locator("#count").textContent(), / · 5 notes$/);
  // Token rows stay folded, except one that carries a note.
  assert.equal(await row(ids.usage).isVisible(), true);
  assert.equal(await row(ids.foldedUsage).isVisible(), false);
  // Open, the inner note shows under its addition, and the row's own note stays.
  await folded.locator(".row-button").click();
  const addition = folded.locator(`details[data-index="${at(ids.attachment)}"]`);
  assert.equal(await addition.locator("xpath=following-sibling::*[1]").getAttribute("class"), "note-block");
  assert.equal(await card("On the attached file").isVisible(), true);
  assert.equal(await card("On the folded row").isVisible(), true);
  await folded.locator(".row-button").click();
  assert.equal(await card("On the attached file").isVisible(), false);
  assert.equal(await card("On the folded row").isVisible(), true);

  // A response's note sits under the whole row, below its token line.
  const response = row(ids.response);
  const metric = await response.locator(".row-button").boundingBox();
  assert.equal(await response.locator(".c-read").textContent(), "75k");
  const callout = await card("On the response").boundingBox();
  assert.ok(callout.y >= metric.y + metric.height, "the note sits under the row");
  assert.equal(await response.locator("xpath=following-sibling::*[1]").getAttribute("class"), "note-block");
  assert.equal(await card("On the queue").isVisible(), true);

  // The kinds filter offers both Notes and Token rows; search reaches an inner note on its own.
  const options = await page.locator("#kind-chips .chip").evaluateAll(chips => chips.map(chip => chip.firstChild.textContent));
  assert.ok(options.includes("Notes") && options.includes("Token rows"), options.join());
  await chooseKinds(page, "note");
  const shownRows = () => page.locator("#events .event:not([hidden]) .row-button").evaluateAll(buttons => buttons.map(b => Number(b.dataset.index)));
  // The response's parts stay together; the message queued while it ran follows them.
  assert.deepEqual(await shownRows(), [at(ids.folded), at(ids.response), at(ids.queue), at(ids.usage)]);
  await chooseKinds(page, "usage");
  assert.deepEqual(await page.locator(".note-card:visible .note-text").allTextContents(), ["On a token row"]);
  await chooseKinds(page);
  await page.locator("#search").fill("attached file");
  await page.waitForFunction(() => / · 1 note$/.test(document.querySelector("#count").textContent));
  assert.deepEqual(await shownRows(), [at(ids.attachment)]);
  assert.equal(await card("On the attached file").isVisible(), true);
  await page.locator("#search").fill("");
  await page.goto(pathToFileURL(html).href + "#range=13500-15500");
  assert.deepEqual(await page.locator(".note-card:visible .note-text").allTextContents(), ["On the response", "On the queue"]);

  // The key names notes and their marks.
  await page.locator("#key summary").click();
  for (const term of ["Note", "Note dots", "Note bars", "Diamond marks", "Context size"]) {
    assert.equal(await page.locator("#key dt", {hasText: new RegExp("^" + term + "$")}).isVisible(), true, term);
  }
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
  await chooseKinds(page, "usage");
  assert.equal(await usageRows.count(), 2);
  await chooseKinds(page);
  assert.equal(await usageRows.count(), 0);
  const output = page.locator("#events .event:not([hidden]) > .row-button").filter({has: page.locator(".c-read", {hasText: /^75k$/})}).filter({has: page.locator(".c-wrote", {hasText: /^637$/})});
  await output.click();
  assert.equal(await page.getByText("Read 75k tokens (23k from cache), wrote 637", {exact: true}).isVisible(), true);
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

async function testGemini(browser, url) {
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.goto(url);
  assert.match(await page.locator("#tool-name").textContent(), /^Gemini CLI/);
  assert.equal(await page.locator("#cwd").textContent(), "/workspace/field-guide");
  assert.deepEqual(await checkLanes(page), ["Input", "Output", "Thinking", "Tool call", "Disk write", "Context size", "Cost"]);
  const shell = page.locator("#events .event:not([hidden]) > .row-button").filter({hasText: "run_shell_command"}).filter({has: page.locator(".c-result", {hasText: /^exit 1$/})}).filter({has: page.locator(".c-read", {hasText: /^1\.2k$/})});
  await shell.waitFor({state: "visible"});
  await shell.press("Enter");
  const shellRow = shell.locator("xpath=..");
  assert.match(await shellRow.locator(".body").textContent(), /Tool call status recorded by Gemini CLI\s*success/);
  assert.match(await shellRow.locator(".body").textContent(), /Output · exit 1/);
  assert.deepEqual(await shellRow.locator(".cost-lines tbody th").allTextContents(), ["Fresh input", "Cache read", "Output"]);
  const notes = await shellRow.locator(".cost-note").allTextContents();
  assert.equal(notes.length, 1);
  assert.match(notes[0], /Tool-use prompt tokens are unpriced/);
  await page.locator("#files .file-pick").filter({hasText: "checklist.md"}).press("Enter");
  await page.locator("#file-chip-name").waitFor({state: "visible"});
  const writes = page.locator("#events .event:not([hidden]) > .row-button").filter({has: page.locator(".kind.write")});
  assert.equal(await writes.count(), 2);
  const diffs = page.locator("#events .event:not([hidden]) .diff-view");
  await writes.first().press("Enter");
  await diffs.first().waitFor({state: "visible"});
  await writes.last().press("Enter");
  await diffs.last().locator(".diff-line.remove code").waitFor({state: "visible"});
  assert.equal(await diffs.count(), 2);
  assert.equal(await diffs.first().locator(".diff-line.add code").textContent(), "+Run the smoke test.");
  assert.equal(await diffs.last().locator(".diff-line.remove code").textContent(), "-Run the smoke test.");
  assert.equal(await diffs.last().locator(".diff-line.add code").textContent(), "+Run the smoke test before deploy.");
  assert.doesNotMatch((await diffs.allTextContents()).join("\n"), /(?:---|\+\+\+) checklist\.md/);
  assert.deepEqual(errors, []);
  await page.close();
}

async function testGeminiNotes(browser, recap) {
  const transcript = resolve(__dirname, "../testdata/gemini/session-example.jsonl");
  const dir = fs.mkdtempSync(join(os.tmpdir(), "recap-gemini-notes-"));
  const notesFile = join(dir, "notes.json");
  const html = join(dir, "trace.html");
  const {server, url} = await serve(recap, notesFile, transcript);
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = watch(page);
  const text = "Review the checklist edit.";
  try {
    await page.goto(url);
    const {events} = JSON.parse(await page.locator("#trace-data").textContent());
    const index = events.findIndex(e => e.write?.operation === "edit");
    const row = page.locator(`#events .row-button[data-index="${index}"]`);
    await row.focus();
    await page.keyboard.press("n");
    await page.locator(".note-editor textarea").fill(text);
    await page.keyboard.press("Control+Enter");
    await editorClosed(page);
    const checkNote = async () => {
      assert.deepEqual(await checkLanes(page), ["Input", "Output", "Thinking", "Tool call", "Disk write", "Context size", "Cost", "Notes"]);
      const note = row.locator("xpath=../following-sibling::*[1]").locator(".note-text");
      assert.equal(await note.textContent(), text);
      await page.locator("#notes-tab").click();
      assert.match(await page.locator("#notes-view").textContent(), /Review the checklist edit\./);
    };
    await checkNote();
    const [saved] = savedNotes(notesFile);
    assert.equal(saved.anchor.source.part, events[index].source.part);
    assert.equal(saved.anchor.event_kind, "write");
    execFileSync(recap, ["trace", transcript, "--notes", notesFile, "--out", html]);
    await page.goto(pathToFileURL(html).href);
    await checkNote();
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
    server.kill();
  }
}

async function testCost(browser, url, unknownURL) {
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.goto(url);
  await waitForChart(page);
  const {header, events} = JSON.parse(await page.locator("#trace-data").textContent());
  const chart = page.locator("#chart");
  assert.match(await chart.getAttribute("aria-label"), /Cost lane/);
  const biggest = events.reduce((best, e, index) => e.cost?.total > (events[best]?.cost?.total ?? -1) ? index : best, -1);
  const at = events[biggest].offset_ms;
  assert.ok(at > 0 && at < header.duration_ms);
  const box = await chart.boundingBox();
  const gutter = await chart.evaluate(el => el.classList.contains("with-context") ? 88 : 76);
  const x = ms => box.x + gutter + ms / header.duration_ms * (box.width - gutter - 12);
  const laneY = box.y + await page.evaluate(() => costTop + costLaneHeight - 4);
  // The real canvas has a colored stack above the baseline at the priciest response.
  const pixel = await chart.evaluate((el, {x, y}) => [...el.getContext("2d").getImageData(
    Math.round(x * devicePixelRatio), Math.round(y * devicePixelRatio), 1, 1
  ).data], {x: x(at) - box.x, y: laneY - box.y});
  assert.ok(pixel[3] > 0 && Math.max(...pixel.slice(0, 3)) - Math.min(...pixel.slice(0, 3)) > 35, pixel.join(","));
  await page.mouse.move(x(at), laneY);
  assert.match(await chart.getAttribute("title"), /^Response cost \$[\d.]+ .*estimate at list prices\nFresh input.*\nCache read.*\nCache write.*\nOutput.*\nRunning total \$[\d.]+ of \$[\d.]+$/s);
  // The four parts and the running total have colours of their own, not a lane's.
  const palette = await chart.evaluate(el => {
    const css = getComputedStyle(el);
    const get = name => css.getPropertyValue("--" + name).trim();
    return {cost: ["cost-input", "cost-read", "cost-write", "cost-output", "cost-total"].map(get), lanes: lanes.map(get)};
  });
  assert.equal(new Set(palette.cost).size, 5);
  assert.ok(palette.cost.every(c => !palette.lanes.includes(c)), palette.cost.join(" "));
  // Between responses the lane still says the running total there.
  const quiet = await page.evaluate(() => {
    const s = costTimeline();
    for (let j = 1; j < s.length; j++) if (s[j].at - s[j - 1].at > header.duration_ms / 60) return (s[j].at + s[j - 1].at) / 2;
  });
  if (quiet != null) {
    await page.mouse.move(x(quiet), laneY);
    assert.match(await chart.getAttribute("title"), /^Cost · .*\nRunning total \$/);
  }
  // The total names itself beside the lane, and the cursor says the response's cost and the spend so far.
  assert.match(await page.locator("#chart-cursor .cursor-cost").textContent() || "", /^(\$[\d.]+ · )?\$[\d.]+ so far$/);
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
  const costHead = page.locator("#column-head button[data-sort='cost']");
  await costHead.click();
  const first = page.locator("#events .event:not([hidden]) .row-button").first();
  assert.equal(await first.getAttribute("data-index"), String(biggest));
  const cost = first.locator(".row-cost");
  const addNote = page.locator("#events .note-add");
  {
    await costHead.focus();
    const closed = await first.boundingBox();
    const closedCost = await cost.boundingBox();
    await first.press("Enter");
    assert.equal(await first.getAttribute("aria-expanded"), "true");
    const [row, amount, note] = await Promise.all([first.boundingBox(), cost.boundingBox(), addNote.boundingBox()]);
    assert.ok(row && amount && note, "open row, cost and Add note are visible");
    assert.equal(row.height, closed.height, "opening keeps the row header height");
    assert.equal(amount.x + amount.width, closedCost.x + closedCost.width, "opening keeps the cost aligned");
    for (const item of [amount, note]) {
      assert.ok(item.x >= row.x && item.x + item.width <= row.x + row.width &&
        item.y >= row.y && item.y + item.height <= row.y + row.height, "cost and Add note fit inside the row");
    }
    assert.ok(note.x + note.width <= amount.x || amount.x + amount.width <= note.x, "cost and Add note do not overlap");
    await first.press("Enter");
  }
  // At 390 the table keeps Elapsed, Kind, Summary and Result; an open row shows the rest.
  await page.setViewportSize({width: 390, height: 900});
  assert.equal(await cost.isVisible(), false);
  assert.deepEqual(await page.locator("#column-head [role='columnheader']").evaluateAll(heads => heads.filter(h => h.offsetWidth).map(h => h.textContent)),
    ["Elapsed", "Kind", "Summary", "Result"]);
  await first.press("Enter");
  assert.match(await first.locator("xpath=..").locator(".row-facts").textContent(), new RegExp("Cost \\" + await page.evaluate(i => money(events[i].cost.total), biggest)));
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 390);
  await first.press("Enter");
  await page.setViewportSize({width: 1440, height: 900});
  await first.click();
  assert.match(await first.locator("xpath=..").textContent(), /Cost breakdown · estimate at list prices/);
  // The breakdown is an aligned table: part, tokens, rate, amount, with a total that matches the row.
  const table = first.locator("xpath=..").locator(".cost-lines");
  assert.deepEqual(await table.locator("thead th").allTextContents(), ["Part", "Tokens", "Per 1M", "Amount"]);
  const lines = events[biggest].cost.lines;
  assert.deepEqual(await table.locator("tbody th").allTextContents(),
    lines.map(line => ({input: "Fresh input", cache_read: "Cache read", cache_write_5m: "Cache write 5m", cache_write_1h: "Cache write 1h", output: "Output"})[line.part]));
  assert.equal(await table.locator("tfoot td").last().textContent(), await page.evaluate(i => money(events[i].cost.total), biggest));
  const cells = await table.locator("tbody td").evaluateAll(tds => tds.map(td => [getComputedStyle(td).textAlign, getComputedStyle(td).fontVariantNumeric]));
  assert.ok(cells.every(([align, figures]) => align === "right" && figures.includes("tabular-nums")), JSON.stringify(cells));
  assert.match(await table.locator("tbody td").nth(1).textContent(), /^\$\d+\.\d{2,}$/);
  // One rule for amounts everywhere.
  assert.deepEqual(await page.evaluate(() => [0, 0.000057, 0.0002, 0.00057, 0.012, 0.0995, 0.4, 3.01853775].map(money)),
    ["$0.00", "under $0.0001", "$0.0002", "$0.00057", "$0.012", "$0.10", "$0.40", "$3.02"]);
  // The cost marks are part of the timeline key, in its list, not a strip of their own.
  assert.equal(await page.locator(".cost-key").count(), 0);
  const terms = await page.locator("#key-marks dt").allTextContents();
  assert.ok(["Cost bars", "Cost parts", "Running total"].every(term => terms.includes(term)), terms.join(", "));
  assert.equal(await page.locator("#key-marks dd .swatch").count(), 5);

  await page.locator("#where-cost > summary").click();
  const top = page.locator("#where-cost [data-event]").first();
  const topId = await top.getAttribute("data-event");
  // The amount sits on the entry's first line, not between its two lines.
  const [linkBox, amountBox] = await Promise.all([top.boundingBox(), top.locator("xpath=ancestor::tr/td").evaluate(td => {
    const text = document.createRange();
    text.selectNodeContents(td);
    return text.getBoundingClientRect();
  })]);
  assert.ok(amountBox.y >= linkBox.y && amountBox.y + amountBox.height <= linkBox.y + linkBox.height, "amount on the first line");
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
    assert.equal(await page.locator("#column-head button[data-sort='cost']:visible, #chart.with-cost, .row-cost:not(:empty)").count(), 0);
    assert.doesNotMatch(await page.locator("#facts").textContent(), /Estimated cost|\$/);
  }
  assert.deepEqual(errors, []);
  await page.close();
}

// Cost and notes on one page: lane order, notes under "Most expensive first", and the selected-period line.
async function testCostWithNotes(browser, recap) {
  const long = resolve(__dirname, "../testdata/trace-long.jsonl");
  const dir = fs.mkdtempSync(join(os.tmpdir(), "recap-cost-notes-"));
  const notesFile = join(dir, "notes.json");
  const html = join(dir, "trace.html");
  const add = (where, text) => execFileSync(recap, ["note", "add", long, "--notes", notesFile, ...where, text]);
  add(["--event", "e11"], "On a priced call");
  add(["--at", "6:00"], "A moment");
  add(["--range", "14:00-18:00"], "A period");
  execFileSync(recap, ["trace", long, "--notes", notesFile, ...clockFlags, "--out", html]);
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = watch(page);
  await page.goto(pathToFileURL(html).href + "#range=780000-1140000");
  assert.deepEqual(await checkLanes(page), ["Input", "Output", "Thinking", "Tool call", "Disk write", "Context size", "Cost", "Notes"]);

  // At 1440 the period's times and its summary with cost share one line, as do Clear range and Note this period.
  const top = async selector => Math.round((await page.locator(selector).boundingBox()).y);
  assert.match(await page.locator("#range-summary").textContent(), /\$[\d.]+ of \$[\d.]+, \d+%$/);
  assert.equal(await top("#range-times"), await top("#range-summary"));
  assert.equal(await top("#clear-range"), await top("#note-period"));
  // At 700 the summary wraps under the times, inside the page.
  await page.setViewportSize({width: 700, height: 900});
  const narrow = await page.evaluate(() => {
    const box = id => document.getElementById(id).getBoundingClientRect();
    return {times: box("range-times"), summary: box("range-summary"), clear: box("clear-range"), note: box("note-period"), wide: document.documentElement.scrollWidth};
  });
  assert.ok(narrow.summary.top >= narrow.times.bottom - 1, "summary under the times");
  assert.ok(narrow.wide <= 700 && narrow.summary.right <= 700 && narrow.note.right <= 700, JSON.stringify(narrow));
  assert.equal(Math.round(narrow.clear.top), Math.round(narrow.note.top));
  await page.setViewportSize({width: 1440, height: 900});

  // Sorted by cost: the event note stays under its event, standalone notes go last, and notes carry no cost.
  await page.locator("#clear-range").click();
  await page.locator("#column-head button[data-sort='cost']").click();
  const order = await page.evaluate(() => [...document.querySelectorAll("#events > :not([hidden])")].map(node =>
    node.classList.contains("note-row") ? "row" : node.classList.contains("note-block") ? "block:" + node.dataset.index :
      node.classList.contains("event") ? "event:" + node.firstChild.dataset.index : ""));
  const events = JSON.parse(await page.locator("#trace-data").textContent()).events;
  const noted = String(events.findIndex(e => e.id === "e11"));
  assert.equal(order[order.indexOf("block:" + noted) - 1], "event:" + noted);
  const firstLoose = order.indexOf("row");
  assert.ok(firstLoose > 0 && order.slice(firstLoose).every(item => item === "row" || item === ""), order.slice(-4).join(" "));
  assert.equal(order.filter(item => item === "row").length, 2);
  const costs = order.filter(item => item.startsWith("event:")).map(item => events[Number(item.slice(6))].cost?.total ?? -1);
  assert.ok(costs.every((cost, i) => i === 0 || costs[i - 1] >= cost), "rows by cost");
  assert.equal(await page.locator("#events .note-row .row-cost, #events .note-block .row-cost").count(), 0);
  // Back in time order, the standalone notes return to their times.
  await page.locator("#sort-clear").click();
  const momentAfter = await page.evaluate(() => {
    const row = [...document.querySelectorAll("#events .note-row")][0];
    return Number(row.nextElementSibling.firstChild.dataset.index);
  });
  assert.ok(events[momentAfter].offset_ms > 360000 && events.slice(0, momentAfter).some(e => e.offset_ms <= 360000));
  assert.deepEqual(errors, []);
  await page.close();
}

async function testRuntimeFacts(browser, recap) {
  const page = await browser.newPage({viewport: {width: 1440, height: 900}});
  const errors = watch(page);
  const temp = fs.mkdtempSync(join(os.tmpdir(), "recap-runtime-"));
  const openFixture = async name => {
    const input = resolve(__dirname, "../testdata/trace-" + name + ".jsonl");
    const output = join(temp, name + ".html");
    execFileSync(recap, ["trace", input, "--out", output, "--notes", join(temp, "notes.json")]);
    await page.goto(pathToFileURL(output).href);
  };
  try {
    await openFixture("codex-runtime");
    assert.match(await page.locator("#facts").textContent(), /1 prompt, 11 responses, 7 commands/);
    assert.match(await page.locator("#facts").textContent(), /Fresh input 385.*Cached input 660.*Cache write 55.*Output 220/);
    const setup = page.getByRole("button", {name: /Setup given to the model/});
    assert.equal(await setup.count(), 1);
    await setup.click();
    assert.equal(await setup.locator("xpath=..").locator(".body summary").filter({hasText: /^Skills available$/}).isVisible(), true);
    const failed = page.getByRole("button", {name: /Command shell.*exit 1/});
    await failed.click();
    assert.equal(await page.getByText("Tool that ran this command").isVisible(), true);
    assert.equal(await page.getByText("Output cut short (321 original tokens, 14 original lines)", {exact: false}).isVisible(), true);
    assert.equal(await page.locator("#files .file-pick[title='$OUT']").count(), 0);
    assert.equal(await page.locator(".scratch-files").getAttribute("open"), null);
    await page.locator(".scratch-files > summary").click();
    assert.equal(await page.locator(".scratch-files .file-pick[title='/tmp/atlas.tmp']").isVisible(), true);
    const merge = page.getByRole("button", {name: /2 files changed by git merge/});
    await merge.click();
    assert.equal(await merge.locator("xpath=..").locator(".body > details").count(), 2);
    await page.locator(".breakdown").first().locator("summary").click();
    assert.match(await page.locator("#records tr").filter({hasText: "world_state"}).textContent(), /Internal snapshot of tools, permissions, environment/);

    await openFixture("claude-bookkeeping");
    assert.equal(await page.getByRole("button", {name: /waited 2 ms in the queue/}).count(), 1);
    const bash = page.locator("#events .row-button").filter({hasText: "git merge --no-commit sample"});
    await bash.click();
    assert.equal(await page.getByText("Saved tool input", {exact: true}).isVisible(), true);
    assert.equal(await page.getByRole("button", {name: /2 files changed by git merge/}).count(), 1);
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
    fs.rmSync(temp, {recursive: true, force: true});
  }
}

async function main() {
  const started = Date.now();
  const [url, longURL, fidelityURL, unknownURL] = process.argv.slice(2, 6).map(file => pathToFileURL(resolve(file)).href);
  const recap = process.argv[6] && resolve(process.argv[6]);
  const geminiURL = process.argv[7] && pathToFileURL(resolve(process.argv[7])).href;
  // CHROME_BIN wins, then a system Chrome, then Playwright's own Chromium.
  const chrome = process.env.CHROME_BIN || (fs.existsSync("/usr/bin/google-chrome") ? "/usr/bin/google-chrome" : undefined);
  const browser = await chromium.launch(chrome ? {executablePath: chrome} : {});
  try {
    await test(browser, url);
    if (longURL) await testFiles(browser, longURL);
    if (fidelityURL) await testFidelity(browser, fidelityURL);
    if (geminiURL) await testGemini(browser, geminiURL);
    await testCost(browser, longURL ?? url, unknownURL);
    if (recap) {
      await testTable(browser, recap);
      await testRuntimeFacts(browser, recap);
      await testServedNotes(browser, recap);
      await testStaticNotes(browser, recap);
      await testJoinedNotes(browser, recap);
      await testCostWithNotes(browser, recap);
      if (geminiURL) await testGeminiNotes(browser, recap);
    }
    console.log("Browser test passed in " + ((Date.now() - started) / 1000).toFixed(1) + " s");
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
