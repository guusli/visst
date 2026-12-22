import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const repo = fileURLToPath(new URL("..", import.meta.url));

export default defineConfig({
  base: "/next/",
  plugins: [react(), tailwindcss()],
  // The chart helpers are shared with the Rails pages, which import them this way.
  resolve: { alias: { utils: `${repo}app/javascript/utils` } },
  build: { outDir: `${repo}public/next`, emptyOutDir: true },
  server: {
    fs: { allow: [repo] },
    // Rails signs in and answers the API, so both stay on this address.
    proxy: { "^/(?!next)": "http://localhost:3000" },
  },
});
