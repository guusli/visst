// Runs the same walk through the new frontend twice: straight on Rails, and
// through proxy.mjs with the reads on Go. Each step's accessibility tree,
// chart shapes and API calls are compared, and screenshots are kept in
// report/ to look at side by side.
import { createHash } from "node:crypto";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { chromium } from "playwright";
import { startProxy } from "./proxy.mjs";

const RAILS_URL = process.env.RAILS_URL ?? "http://localhost:33000";
const GO_URL = process.env.GO_URL ?? "http://localhost:33001";
const PROXY_PORT = Number(process.env.PROXY_PORT ?? 33100);
const COOKIE_FILE = process.env.COOKIE_FILE;
const REPORT = new URL("./report/", import.meta.url).pathname;

const steps = [
  {
    name: "dashboard",
    run: (page) => page.goto("/next"),
  },
  {
    name: "dashboard-last-365-days",
    run: (page) => page.getByLabel("Period").selectOption("last_365_days"),
  },
  {
    name: "dashboard-all-time",
    run: (page) => page.getByLabel("Period").selectOption("all_time"),
  },
  {
    name: "transactions",
    run: (page) => page.goto("/next/transactions"),
  },
  {
    name: "transactions-search",
    run: (page) => page.getByLabel("Search").fill("star"),
  },
  {
    name: "transactions-expenses",
    run: async (page) => {
      await page.getByLabel("Search").fill("");
      await settle(page);
      await page.locator("summary", { hasText: "Type" }).click();
      await page.getByRole("checkbox", { name: "Expense" }).check();
      await page.keyboard.press("Escape");
    },
  },
  {
    name: "transactions-uncategorized",
    run: async (page) => {
      await page.getByRole("button", { name: "Clear filters" }).click();
      await settle(page);
      await page.locator("summary", { hasText: "Categories" }).click();
      await page.getByRole("checkbox", { name: "Uncategorized" }).check();
      await page.keyboard.press("Escape");
    },
  },
  {
    name: "transactions-dates",
    run: (page) => page.goto("/next/transactions?start_date=2026-12-01&end_date=2026-12-31"),
  },
  {
    name: "accounts",
    run: (page) => page.goto("/next/accounts"),
  },
  {
    // A write: Rails must accept the CSRF token that came from Go's /me.
    name: "recategorize-and-undo",
    run: async (page, run) => {
      await page.goto("/next/transactions");
      await settle(page);
      const select = page.getByLabel(/^Category for /).first();
      const original = await select.inputValue();
      const other = await select.locator("option").evaluateAll(
        (options, current) => options.map((option) => option.value).find((value) => value !== current),
        original,
      );
      for (const value of [other, original]) {
        const saved = page.waitForResponse((response) => response.request().method() === "PATCH");
        await select.selectOption(value);
        const response = await saved;
        run.writes.push({ status: response.status(), backend: response.headers()["x-parity-backend"] ?? "rails" });
        await settle(page);
      }
    },
  },
];

async function main() {
  if (!COOKIE_FILE) throw new Error("Set COOKIE_FILE to a file holding a signed-in Cookie header value.");
  const cookies = parseCookies((await readFile(COOKIE_FILE, "utf8")).trim());

  await rm(REPORT, { recursive: true, force: true });
  const proxy = await startProxy({ port: PROXY_PORT, railsUrl: RAILS_URL, goUrl: GO_URL });
  const browser = await chromium.launch();
  try {
    const rails = await walk(browser, "rails", RAILS_URL, cookies);
    const go = await walk(browser, "go", `http://localhost:${PROXY_PORT}`, cookies);
    const problems = compare(rails, go);
    await writeSummary(rails, go, problems);
    console.log(problems.length === 0 ? "\nParity: no differences." : `\nParity: ${problems.length} problem(s), see report/summary.md`);
    process.exitCode = problems.length === 0 ? 0 : 1;
  } finally {
    await browser.close();
    proxy.close();
  }
}

async function walk(browser, name, baseURL, cookies) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1280, height: 900 } });
  await context.addCookies(cookies.map(([cookieName, value]) => ({ name: cookieName, value, url: baseURL })));
  const page = await context.newPage();
  const run = { name, steps: [], apiCalls: [], errors: [], writes: [] };
  track(page, run);

  await mkdir(`${REPORT}${name}`, { recursive: true });
  for (const step of steps) {
    try {
      await step.run(page, run);
      await settle(page);
      run.steps.push({ name: step.name, ...(await capture(page)) });
      await page.screenshot({ path: `${REPORT}${name}/${step.name}.png`, fullPage: true });
      console.log(`${name.padEnd(5)} ${step.name}`);
    } catch (error) {
      run.steps.push({ name: step.name, failed: error.message.split("\n")[0] });
      console.log(`${name.padEnd(5)} ${step.name} FAILED: ${error.message.split("\n")[0]}`);
    }
  }
  await context.close();
  return run;
}

function track(page, run) {
  page.inflight = 0;
  page.on("request", (request) => {
    if (request.url().includes("/api/")) page.inflight++;
  });
  const done = (request) => {
    if (request.url().includes("/api/")) page.inflight--;
  };
  page.on("requestfinished", done);
  page.on("requestfailed", (request) => {
    done(request);
    run.errors.push(`request failed: ${request.method()} ${request.url()}`);
  });
  page.on("response", (response) => {
    const url = new URL(response.url());
    if (!url.pathname.startsWith("/api/")) return;
    const backend = response.headers()["x-parity-backend"] ?? "rails";
    run.apiCalls.push({ method: response.request().method(), path: url.pathname, status: response.status(), backend });
    if (response.status() >= 400) run.errors.push(`${response.status()} from ${backend}: ${response.request().method()} ${url.pathname}${url.search}`);
  });
  page.on("console", (message) => {
    if (message.type() === "error") run.errors.push(`console: ${message.text()}`);
  });
  page.on("pageerror", (error) => run.errors.push(`page error: ${error.message}`));
}

// Waits until the API has been quiet for a moment, since the frontend loads
// data after each click.
async function settle(page) {
  let quietSince = Date.now();
  const deadline = Date.now() + 15_000;
  while (Date.now() < deadline) {
    if (page.inflight > 0) quietSince = Date.now();
    else if (Date.now() - quietSince > 400) break;
    await page.waitForTimeout(50);
  }
  await page.waitForFunction(() => !document.querySelector("[aria-busy=true]"), null, { timeout: 15_000 });
}

async function capture(page) {
  const url = page.url().replace(/^https?:\/\/[^/]+/, "");
  const tree = await page.locator("body").ariaSnapshot();
  const charts = await page.locator("svg").evaluateAll((svgs) =>
    svgs
      .filter((svg) => svg.getBoundingClientRect().width > 100)
      .map((svg) => [...svg.querySelectorAll("path, rect, text")].map((element) => element.getAttribute("d") ?? element.textContent ?? "").join("|")),
  );
  return { url, tree, charts: charts.map((chart) => createHash("sha1").update(chart).digest("hex").slice(0, 10)) };
}

function compare(rails, go) {
  const problems = [];
  for (const [index, railsStep] of rails.steps.entries()) {
    const goStep = go.steps[index];
    const label = railsStep.name;
    if (railsStep.failed || goStep.failed) {
      problems.push(`${label}: step failed (rails: ${railsStep.failed ?? "ok"}, go: ${goStep.failed ?? "ok"})`);
      continue;
    }
    if (railsStep.url !== goStep.url) problems.push(`${label}: url ${railsStep.url} vs ${goStep.url}`);
    if (railsStep.tree !== goStep.tree) problems.push(`${label}: the page differs\n${firstDifference(railsStep.tree, goStep.tree)}`);
    if (railsStep.charts.join() !== goStep.charts.join()) problems.push(`${label}: chart shapes differ`);
  }
  for (const error of go.errors) if (!rails.errors.includes(error.replace("from go", "from rails"))) problems.push(`go run: ${error}`);
  for (const error of rails.errors) problems.push(`rails run: ${error}`);

  const servedByGo = new Set(go.apiCalls.filter((call) => call.backend === "go").map((call) => call.path));
  for (const path of ["/api/v1/me", "/api/v1/accounts", "/api/v1/dashboard", "/api/v1/transactions"]) {
    if (!servedByGo.has(path)) problems.push(`go run: ${path} was never served by Go`);
  }
  const goWrites = go.writes.map((write) => `${write.status} ${write.backend}`).join(", ");
  if (go.writes.length !== 2 || go.writes.some((write) => write.status !== 200 || write.backend !== "rails")) {
    problems.push(`go run: writes were ${goWrites || "not made"}, expected two 200s from Rails`);
  }
  return problems;
}

function firstDifference(a, b) {
  const left = a.split("\n");
  const right = b.split("\n");
  const index = left.findIndex((line, i) => line !== right[i]);
  const at = index === -1 ? Math.min(left.length, right.length) : index;
  return `    rails: ${left[at]?.trim() ?? "(end)"}\n    go:    ${right[at]?.trim() ?? "(end)"}`;
}

async function writeSummary(rails, go, problems) {
  const count = (run, backend) => run.apiCalls.filter((call) => call.backend === backend).length;
  const lines = [
    "# Parity check",
    "",
    `Rails run: ${rails.apiCalls.length} API calls. Go run: ${count(go, "go")} served by Go, ${count(go, "rails")} by Rails.`,
    `Writes in the Go run: ${go.writes.map((write) => `${write.status} from ${write.backend}`).join(", ") || "none"}.`,
    "",
    "| Step | Same page | Same charts | Screenshots |",
    "|---|---|---|---|",
    ...rails.steps.map((step, index) => {
      const other = go.steps[index];
      const same = (value) => (step.failed || other.failed ? "failed" : value ? "yes" : "**no**");
      return `| ${step.name} | ${same(step.tree === other.tree)} | ${same(step.charts?.join() === other.charts?.join())} | [rails](rails/${step.name}.png), [go](go/${step.name}.png) |`;
    }),
    "",
    "## Problems",
    "",
    ...(problems.length ? problems.map((problem) => `- ${problem}`) : ["None."]),
    "",
  ];
  await writeFile(`${REPORT}summary.md`, lines.join("\n"));
}

function parseCookies(header) {
  return header.split(/;\s*/).map((pair) => {
    const index = pair.indexOf("=");
    return [pair.slice(0, index), pair.slice(index + 1)];
  });
}

await main();
