import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  base: "/ui/",
  plugins: [react()],
  server: {
    proxy: {
      "/api": "http://127.0.0.1:20188",
      "/stats": "http://127.0.0.1:20188",
      "/health": "http://127.0.0.1:20188",
    },
  },
});
