import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const server = "http://localhost:3001";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    // The Go server signs in and answers the API; the bank returns to it too.
    proxy: { "/api": server, "/enable_banking_items": server },
  },
});
