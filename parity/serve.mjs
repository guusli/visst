// Lets you use the new frontend with its reads on Go: open
// http://localhost:3402/next. Like proxy.mjs, it sends the reads Go serves to
// Go and the rest to Rails. Each answer Go gives is also asked of Rails in
// the background, and any difference is printed and written to
// report/live-diffs.log. The user always gets Go's answer.
import { appendFile, mkdir } from "node:fs/promises";
import http from "node:http";
import { backendFor } from "./proxy.mjs";

const PORT = Number(process.env.PORT ?? 3402);
const RAILS_URL = new URL(process.env.RAILS_URL ?? "http://localhost:3400");
const GO_URL = new URL(process.env.GO_URL ?? "http://localhost:3401");
const LOG = new URL("./report/live-diffs.log", import.meta.url).pathname;
const IGNORED_KEYS = new Set(["csrf_token"]);

const stats = { go: 0, rails: 0, same: 0, different: 0 };

function forward(request, body, target) {
  return new Promise((resolve, reject) => {
    const upstream = http.request(
      {
        hostname: target.hostname,
        port: target.port,
        path: request.url,
        method: request.method,
        headers: { ...request.headers, host: request.headers.host ?? `localhost:${PORT}` },
      },
      (response) => {
        const chunks = [];
        response.on("data", (chunk) => chunks.push(chunk));
        response.on("end", () => resolve({ status: response.statusCode, headers: response.headers, body: Buffer.concat(chunks) }));
        response.on("error", reject);
      },
    );
    upstream.on("error", reject);
    upstream.end(body);
  });
}

function readBody(request) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    request.on("data", (chunk) => chunks.push(chunk));
    request.on("end", () => resolve(Buffer.concat(chunks)));
    request.on("error", reject);
  });
}

// Numbers compare by value, so Ruby's 10.0 and Go's 10 are the same.
function differences(path, rails, go, out = []) {
  if (Array.isArray(rails)) {
    if (!Array.isArray(go)) return out.push(`${path}: rails array, go ${JSON.stringify(go)?.slice(0, 80)}`), out;
    if (rails.length !== go.length) out.push(`${path}: rails ${rails.length} items, go ${go.length}`);
    for (let i = 0; i < Math.min(rails.length, go.length); i++) differences(`${path}[${i}]`, rails[i], go[i], out);
    return out;
  }
  if (rails && typeof rails === "object") {
    if (!go || typeof go !== "object" || Array.isArray(go)) return out.push(`${path}: rails object, go ${JSON.stringify(go)?.slice(0, 80)}`), out;
    for (const key of new Set([...Object.keys(rails), ...Object.keys(go)])) {
      if (IGNORED_KEYS.has(key)) continue;
      if (!(key in go)) out.push(`${path}.${key}: missing in go`);
      else if (!(key in rails)) out.push(`${path}.${key}: only in go`);
      else differences(`${path}.${key}`, rails[key], go[key], out);
    }
    return out;
  }
  if (rails !== go) out.push(`${path}: rails ${JSON.stringify(rails)?.slice(0, 80)}, go ${JSON.stringify(go)?.slice(0, 80)}`);
  return out;
}

function parse(buffer) {
  try {
    return JSON.parse(buffer.toString("utf8"));
  } catch {
    return buffer.toString("utf8");
  }
}

async function shadowCompare(request, goResponse) {
  try {
    const railsResponse = await forward(request, Buffer.alloc(0), RAILS_URL);
    const found = differences("$", parse(railsResponse.body), parse(goResponse.body));
    if (railsResponse.status !== goResponse.status) found.unshift(`status: rails ${railsResponse.status}, go ${goResponse.status}`);
    if (found.length === 0) {
      stats.same++;
      return;
    }
    stats.different++;
    const entry = `${new Date().toISOString()} DIFF ${request.url}\n${found.slice(0, 20).map((line) => `  ${line}`).join("\n")}${found.length > 20 ? `\n  ... ${found.length - 20} more` : ""}\n`;
    console.log(entry);
    await appendFile(LOG, entry);
  } catch (error) {
    console.log(`could not compare ${request.url}: ${error.message}`);
  }
}

const server = http.createServer(async (request, response) => {
  const backend = backendFor(request.method, request.url);
  stats[backend]++;
  try {
    const body = await readBody(request);
    const answer = await forward(request, body, backend === "go" ? GO_URL : RAILS_URL);
    response.writeHead(answer.status, { ...answer.headers, "x-parity-backend": backend });
    response.end(answer.body);
    if (backend === "go") shadowCompare(request, answer);
  } catch (error) {
    response.writeHead(502, { "content-type": "text/plain", "x-parity-backend": backend });
    response.end(`${backend} unreachable: ${error.message}`);
  }
});

await mkdir(new URL("./report/", import.meta.url).pathname, { recursive: true });
server.listen(PORT, process.env.HOST ?? "127.0.0.1", () => {
  console.log(`Open http://localhost:${PORT}/next  (reads: Go ${GO_URL.origin}, everything else: Rails ${RAILS_URL.origin})`);
});
setInterval(() => {
  console.log(`served by go ${stats.go}, by rails ${stats.rails}; go answers checked: ${stats.same} same, ${stats.different} different`);
}, 60_000).unref();
