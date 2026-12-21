import { defineConfig } from "vite";
import tailwind from "@tailwindcss/vite";
const backend = `http://127.0.0.1:${process.env.CONSOLE_PORT || "8083"}`;
export default defineConfig({
  base: "/ui/",
  plugins: [tailwind()],
  build: {
    rolldownOptions: {
      onwarn(warning, warn) {
        // Client-only SPA. Server component markers in React libraries are inert here.
        if (
          warning.code === "MODULE_LEVEL_DIRECTIVE" &&
          warning.message.includes("use client")
        )
          return;
        warn(warning);
      },
    },
  },
  server: {
    host: "127.0.0.1",
    proxy: { "^/(?!ui(?:/|$)|@|src/|node_modules/)": backend },
  },
});
