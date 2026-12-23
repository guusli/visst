// Sends the API reads the Go backend serves to Go and everything else to
// Rails, so the frontend sees one origin. Every response says which backend
// answered in the x-parity-backend header.
import http from "node:http";

const GO_ROUTES = ["/api/v1/me", "/api/v1/accounts", "/api/v1/dashboard", "/api/v1/transactions"];

export function backendFor(method, url) {
  const path = url.split("?")[0];
  return method === "GET" && GO_ROUTES.includes(path) ? "go" : "rails";
}

export function startProxy({ port, railsUrl, goUrl }) {
  const targets = { rails: new URL(railsUrl), go: new URL(goUrl) };

  const server = http.createServer((request, response) => {
    const backend = backendFor(request.method, request.url);
    const target = targets[backend];
    const upstream = http.request(
      {
        hostname: target.hostname,
        port: target.port,
        path: request.url,
        method: request.method,
        headers: { ...request.headers, host: `localhost:${port}` },
      },
      (upstreamResponse) => {
        response.writeHead(upstreamResponse.statusCode, { ...upstreamResponse.headers, "x-parity-backend": backend });
        upstreamResponse.pipe(response);
      },
    );
    upstream.on("error", (error) => {
      response.writeHead(502, { "content-type": "text/plain", "x-parity-backend": backend });
      response.end(`${backend} unreachable: ${error.message}`);
    });
    request.pipe(upstream);
  });

  return new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(port, () => resolve(server));
  });
}
